package transform

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/broker"
	"github.com/muratcanozdemir/data_structures/capstone/mq"
)

func handle(t *testing.T, h mq.Handler, value string, headers ...string) (broker.Outgoing, error) {
	t.Helper()
	m := broker.Message{Key: "k", Value: value, Headers: map[string]string{}}
	for i := 0; i < len(headers); i += 2 {
		m.Headers[headers[i]] = headers[i+1]
	}
	out, err := h(t.Context(), m)
	if err != nil {
		return broker.Outgoing{}, err
	}
	if len(out) != 1 {
		t.Fatal(out)
	}
	return out[0], nil
}

func TestEnrichAddsWhatIsKnown(t *testing.T) {
	down := errors.New("the directory is down")
	h := Enrich("out", "order/2", "customer", func(_ context.Context, key string) (map[string]any, error) {
		switch key {
		case "1":
			return map[string]any{"name": "Ann", "customer": "other"}, nil
		case "2":
			return nil, ErrUnknown
		case "3":
			return nil, down
		}
		return nil, nil
	})
	got, err := handle(t, h, `{"customer":1,"total":9007199254740993}`, "trace", "t", broker.FormatHeader, "order/1")
	if err != nil || got.Value != `{"customer":1,"name":"Ann","total":9007199254740993}` ||
		got.Topic != "out" || got.Key != "k" || got.Headers["trace"] != "t" || got.Headers[broker.FormatHeader] != "order/2" {
		t.Fatal(got, err)
	}
	if got, err = handle(t, h, `{"customer":4}`); err != nil || got.Value != `{"customer":4}` {
		t.Fatal(got, err)
	}
	for _, bad := range []string{`{"customer":2}`, `{}`, `[1]`, `null`, `{"customer":1} {}`, `nonsense`} {
		if _, err := handle(t, h, bad); !errors.Is(err, mq.ErrInvalid) {
			t.Error(bad, err)
		}
	}
	if _, err := handle(t, h, `{"customer":3}`); !errors.Is(err, down) || errors.Is(err, mq.ErrInvalid) {
		t.Fatal("a lookup that failed must be tried again:", err)
	}
}

func TestKeepDropsTheRest(t *testing.T) {
	h := Keep("out", "", "id", "total", "absent")
	got, err := handle(t, h, `{"id":7,"card":"4111","total":2.50}`)
	if err != nil || got.Value != `{"id":7,"total":2.50}` || len(got.Headers) != 0 {
		t.Fatal(got, err)
	}
	if _, err := handle(t, h, `7`); !errors.Is(err, mq.ErrInvalid) {
		t.Fatal(err)
	}
}

type payment struct {
	ID    string
	Cents int
}

// till writes payments as "id:pounds.pence".
type till struct{}

func (till) Encode(p payment) (mq.Publication, error) {
	if p.Cents < 0 {
		return mq.Publication{}, errors.New("a till takes no refunds")
	}
	return mq.Publication{Value: fmt.Sprintf("%s:%d.%02d", p.ID, p.Cents/100, p.Cents%100),
		Headers: map[string]string{broker.FormatHeader: "till/1"}}, nil
}

func (till) Decode(m broker.Message) (payment, error) {
	id, amount, ok := strings.Cut(m.Value, ":")
	cents, err := strconv.Atoi(strings.Replace(amount, ".", "", 1))
	if !ok || err != nil {
		return payment{}, errors.New("not a till's line")
	}
	return payment{id, cents}, nil
}

func TestCanonicalModelJoinsFormats(t *testing.T) {
	model := NewCanonical("payment/1", func(p payment) string { return p.ID })
	model.Add("till/1", till{})
	model.Add("web/1", mq.JSON[payment]("web/1", nil))
	in := model.Normalize("payments")
	want := `{"ID":"a","Cents":1250}`
	for _, test := range []struct{ value, format string }{
		{"a:12.50", "till/1"}, {want, "web/1"}, {want, "payment/1"},
	} {
		got, err := handle(t, in, test.value, broker.FormatHeader, test.format, "trace", "t")
		if err != nil || got.Value != want || got.Headers[broker.FormatHeader] != "payment/1" ||
			got.Headers["trace"] != "t" || got.Key != "a" {
			t.Fatal(test, got, err)
		}
	}
	for _, bad := range []struct{ value, format string }{{want, ""}, {want, "other/1"}, {"x", "till/1"}} {
		if _, err := handle(t, in, bad.value, broker.FormatHeader, bad.format); !errors.Is(err, mq.ErrInvalid) {
			t.Error(bad, err)
		}
	}
	out, err := model.Deliver("tills", "till/1")
	if err != nil {
		t.Fatal(err)
	}
	got, err := handle(t, out, want, broker.FormatHeader, "payment/1")
	if err != nil || got.Value != "a:12.50" || got.Headers[broker.FormatHeader] != "till/1" || got.Key != "k" {
		t.Fatal(got, err)
	}
	for _, bad := range []string{`{"ID":"a","Cents":-1}`, `x`} {
		if _, err := handle(t, out, bad); !errors.Is(err, mq.ErrInvalid) {
			t.Error(bad, err)
		}
	}
	if _, err := model.Deliver("x", "none/1"); err == nil {
		t.Fatal("delivered in a format nobody added")
	}
}

func TestRoutingSlipTakesAMessageThroughItsSteps(t *testing.T) {
	add := func(letter string) mq.Handler {
		return Step(func(_ context.Context, m broker.Message) (broker.Message, error) {
			m.Value += letter
			m.Headers = map[string]string{SlipHeader: "elsewhere"}
			return m, nil
		})
	}
	first, err := Slipped(broker.Outgoing{Value: "-"}, "check", "price", "done")
	if err != nil || first.Topic != "check" || first.Headers[SlipHeader] != "price,done" {
		t.Fatal(first, err)
	}
	second, err := handle(t, add("c"), first.Value, SlipHeader, first.Headers[SlipHeader])
	if err != nil || second.Topic != "price" || second.Value != "-c" {
		t.Fatal(second, err)
	}
	third, err := handle(t, add("p"), second.Value, SlipHeader, second.Headers[SlipHeader])
	if err != nil || third.Topic != "done" || third.Value != "-cp" || third.Headers[SlipHeader] != "" {
		t.Fatal(third, err)
	}
	if _, err := handle(t, add("x"), third.Value); !errors.Is(err, mq.ErrInvalid) {
		t.Fatal("a step past the end:", err)
	}
	if _, err := handle(t, add("x"), "v", SlipHeader, "a,,b"); !errors.Is(err, mq.ErrInvalid) {
		t.Fatal(err)
	}
	failing := Step(func(context.Context, broker.Message) (broker.Message, error) {
		return broker.Message{}, errors.New("no")
	})
	if _, err := handle(t, failing, "v", SlipHeader, "a"); err == nil {
		t.Fatal("error lost")
	}
	for _, steps := range [][]string{nil, {""}, {"a,b"}} {
		if _, err := Slipped(broker.Outgoing{}, steps...); err == nil {
			t.Error(steps, "accepted")
		}
	}
}

package minilm

import (
	"encoding/json"
	"math"
	"os"
	"slices"
	"sync"
	"testing"
)

// load returns the real model, which is fetched by fetch.sh. Without it the
// test is skipped, unless MINILM_REQUIRED says it must be there, as CI does.
func load(t *testing.T) *Model {
	t.Helper()
	m, err := Load("../data/minilm")
	if err != nil {
		if os.Getenv("MINILM_REQUIRED") != "" {
			t.Fatal(err)
		}
		t.Skipf("run minilm/fetch.sh in capstone to test the model: %v", err)
	}
	return m
}

// The reference was made with the official ONNX export of the model and the
// Hugging Face tokenizer.
func TestAgainstReference(t *testing.T) {
	m := load(t)
	data, err := os.ReadFile("testdata/reference.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Text   string
		IDs    []int
		Vector []float32
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		ids := m.tokens(c.Text)
		ids = ids[:min(len(ids), window-2)]
		if want := c.IDs[1 : len(c.IDs)-1]; !slices.Equal(ids, want) {
			t.Fatalf("%.40q: tokens %v, want %v", c.Text, ids, want)
		}
		got := m.encode(ids)
		for i := range got {
			if math.Abs(float64(got[i]-c.Vector[i])) > 1e-4 {
				t.Fatalf("%.40q: number %d is %v, want %v", c.Text, i, got[i], c.Vector[i])
			}
		}
	}
}

func TestMeaning(t *testing.T) {
	m := load(t)
	car := m.Query("My car will not start.")
	alike := dot(car, m.Query("The automobile's engine refuses to turn over."))
	unlike := dot(car, m.Query("This cake needs more sugar."))
	if alike < unlike+0.2 {
		t.Fatalf("alike %.2f, unlike %.2f", alike, unlike)
	}
}

func TestLongDocument(t *testing.T) {
	m := load(t)
	short := m.Document("Title", "a few words")
	long := m.Document("Title", string(slices.Repeat([]byte("word "), 600)))
	if len(short) != 1 || len(long) != 3 {
		t.Fatalf("%d and %d windows", len(short), len(long))
	}
}

// Search answers requests side by side with one model, so the race detector
// has to see it used that way.
func TestSharedModel(t *testing.T) {
	m := load(t)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			m.Query("a few words")
			m.Document("Title", "a few words")
		})
	}
	wg.Wait()
}

func TestWords(t *testing.T) {
	got := words("Héllo, İstanbul's  é $5\x00 中文")
	want := []string{"hello", ",", "istanbul", "'", "s", "e", "$", "5", "中", "文"}
	if !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
	vocabulary := map[string]int{unknown: 0, "un": 1, "##believ": 2, "##able": 3}
	if got := pieces(vocabulary, "unbelievable"); !slices.Equal(got, []int{1, 2, 3}) {
		t.Fatal(got)
	}
	if got := pieces(vocabulary, "unbelievably"); !slices.Equal(got, []int{0}) {
		t.Fatal(got)
	}
}

func TestRefusesDamage(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(dir+"/vocab.txt", []byte("[UNK]\n[CLS]\n[SEP]\n"), 0o600)
	for _, content := range []string{"", "short", "\xff\xff\xff\xff\xff\xff\xff\xff{}", "\x02\x00\x00\x00\x00\x00\x00\x00{}"} {
		os.WriteFile(dir+"/model.safetensors", []byte(content), 0o600)
		if _, err := Load(dir); err == nil {
			t.Fatalf("loaded %q", content)
		}
	}
}

func BenchmarkWindow(b *testing.B) {
	m, err := Load("../data/minilm")
	if err != nil {
		b.Skip(err)
	}
	ids := slices.Repeat([]int{2000}, window-2)
	for b.Loop() {
		m.encode(ids)
	}
}

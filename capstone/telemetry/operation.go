package telemetry

import (
	"context"
	"time"
)

// Operation is a step worth counting and timing: name_total counts it by
// result, ok or error, and name_seconds is how long it took. Each method
// starts one and returns the function that ends it, which takes a pointer to
// the step's error, or nil if it cannot fail:
//
//	func (db *DB) flush() (err error) {
//		defer flushes.Time()(&err)
type Operation struct {
	name  string
	count Counter
	took  Histogram
}

// NewOperation registers the two metrics of an operation.
func NewOperation(name, help string) Operation {
	return Operation{name, NewCounter(name+"_total", help, "result"), NewHistogram(name+"_seconds", help)}
}

func (o Operation) end(start time.Time, span *Span, failed *error) {
	var err error
	if failed != nil {
		err = *failed
	}
	result := "ok"
	if err != nil {
		result = "error"
	}
	o.count.Inc(result)
	o.took.Since(start)
	span.End(err)
}

// Time counts and times a step without tracing it, for one too frequent or too
// small to be worth a span.
func (o Operation) Time() func(*error) {
	start := time.Now()
	return func(err *error) { o.end(start, nil, err) }
}

// Trace also traces the step, in a new trace if ctx has none.
func (o Operation) Trace(ctx context.Context) (context.Context, func(*error)) {
	start := time.Now()
	ctx, span := Start(ctx, o.name)
	return ctx, func(err *error) { o.end(start, span, err) }
}

// Within also traces the step, but only as part of a trace ctx already has.
func (o Operation) Within(ctx context.Context) (context.Context, func(*error)) {
	start := time.Now()
	ctx, span := Child(ctx, o.name)
	return ctx, func(err *error) { o.end(start, span, err) }
}

// Total is how many times the operation ended with this result.
func (o Operation) Total(result string) float64 { return o.count.Value(result) }

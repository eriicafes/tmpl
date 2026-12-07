package tmpl

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAwaitFunc(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	tests := []struct {
		name  string
		ctx   context.Context
		await func(ctx context.Context) (string, error)
		data  string
		err   error
		// errText is the expected error message when err is nil.
		errText string
	}{
		{
			name: "resolved",
			ctx:  context.Background(),
			await: func(ctx context.Context) (string, error) {
				value := NewAsync[string, error]()
				value.Ok("done")
				return Await(ctx, value)
			},
			data: "done",
		},
		{
			name: "resolves later",
			ctx:  context.Background(),
			await: func(ctx context.Context) (string, error) {
				return Await(ctx, Go(func(value Async[string, error]) {
					time.Sleep(10 * time.Millisecond)
					value.Ok("later")
				}))
			},
			data: "later",
		},
		{
			name: "resolved with canceled context",
			ctx:  canceled,
			await: func(ctx context.Context) (string, error) {
				value := NewAsync[string, error]()
				value.Ok("done")
				return Await(ctx, value)
			},
			data: "done",
		},
		{
			name: "error",
			ctx:  context.Background(),
			await: func(ctx context.Context) (string, error) {
				value := NewAsync[string, error]()
				value.Err(errAwaitTest)
				return Await(ctx, value)
			},
			err: errAwaitTest,
		},
		{
			name: "non-error failure",
			ctx:  context.Background(),
			await: func(ctx context.Context) (string, error) {
				value := NewAsync[string, string]()
				value.Err("bad input")
				return Await(ctx, value)
			},
			errText: "bad input",
		},
		{
			name: "pending with canceled context",
			ctx:  canceled,
			await: func(ctx context.Context) (string, error) {
				return Await(ctx, NewAsync[string, error]())
			},
			err: context.Canceled,
		},
		{
			name: "nil",
			ctx:  context.Background(),
			await: func(ctx context.Context) (string, error) {
				return Await[string, error](ctx, nil)
			},
			errText: "tmpl: Async is nil",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			data, err := test.await(test.ctx)
			if data != test.data {
				t.Errorf("expected: %q, got: %q", test.data, data)
			}
			switch {
			case test.err != nil && !errors.Is(err, test.err):
				t.Errorf("expected err: %v, got: %v", test.err, err)
			case test.errText != "" && (err == nil || err.Error() != test.errText):
				t.Errorf("expected err: %q, got: %v", test.errText, err)
			case test.err == nil && test.errText == "" && err != nil:
				t.Errorf("expected err: nil, got: %v", err)
			}
		})
	}
}

func TestAwaitFuncNilData(t *testing.T) {
	value := NewAsync[any, error]()
	value.Ok(nil)
	data, err := Await(context.Background(), value)
	if data != nil || err != nil {
		t.Errorf("expected: (<nil>, <nil>), got: (%v, %v)", data, err)
	}
}

type validationError struct{ Field string }

func TestTryAwaitFunc(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	tests := []struct {
		name   string
		ctx    context.Context
		value  func() Async[string, validationError]
		result Result[string, validationError]
		err    error
	}{
		{
			name: "ok",
			ctx:  context.Background(),
			value: func() Async[string, validationError] {
				value := NewAsync[string, validationError]()
				value.Ok("done")
				return value
			},
			result: Result[string, validationError]{Ok: true, Data: "done"},
		},
		{
			name: "resolves later",
			ctx:  context.Background(),
			value: func() Async[string, validationError] {
				return Go(func(value Async[string, validationError]) {
					time.Sleep(10 * time.Millisecond)
					value.Err(validationError{Field: "title"})
				})
			},
			result: Result[string, validationError]{Err: validationError{Field: "title"}},
		},
		{
			name: "failed",
			ctx:  context.Background(),
			value: func() Async[string, validationError] {
				value := NewAsync[string, validationError]()
				value.Err(validationError{Field: "name"})
				return value
			},
			result: Result[string, validationError]{Err: validationError{Field: "name"}},
		},
		{
			name: "resolved with canceled context",
			ctx:  canceled,
			value: func() Async[string, validationError] {
				value := NewAsync[string, validationError]()
				value.Ok("done")
				return value
			},
			result: Result[string, validationError]{Ok: true, Data: "done"},
		},
		{
			name:  "pending with canceled context",
			ctx:   canceled,
			value: NewAsync[string, validationError],
			err:   context.Canceled,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result, err := TryAwait(test.ctx, test.value())
			if result != test.result {
				t.Errorf("expected: %+v, got: %+v", test.result, result)
			}
			if !errors.Is(err, test.err) {
				t.Errorf("expected err: %v, got: %v", test.err, err)
			}
		})
	}

	t.Run("nil", func(t *testing.T) {
		_, err := TryAwait[string, error](context.Background(), nil)
		if err == nil || err.Error() != "tmpl: Async is nil" {
			t.Errorf("expected err: %q, got: %v", "tmpl: Async is nil", err)
		}
	})

	t.Run("failed with nil error", func(t *testing.T) {
		value := NewAsync[string, error]()
		value.Err(nil)
		result, err := TryAwait(context.Background(), value)
		if result.Ok || result.Err != nil || err != nil {
			t.Errorf("expected: failed result, got: (%+v, %v)", result, err)
		}
	})
}

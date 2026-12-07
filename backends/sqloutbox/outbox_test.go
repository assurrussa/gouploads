package sqloutbox

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/assurrussa/outbox/outbox"
)

type putFunc func(context.Context, string, string, time.Time) (outbox.JobID, error)

func (f putFunc) Put(ctx context.Context, name, payload string, at time.Time) (outbox.JobID, error) {
	return f(ctx, name, payload, at)
}

func TestProducerRequiresThisRuntimesExactBinding(t *testing.T) {
	for _, driver := range []string{"mysql", "sqlite"} {
		t.Run(driver, func(t *testing.T) {
			r, err := New(driver, new(sql.DB))
			if err != nil {
				t.Fatal(err)
			}
			other, err := New(driver, new(sql.DB))
			if err != nil {
				t.Fatal(err)
			}
			tx := new(sql.Tx) // The fake producer observes context, never issues SQL.
			ctx := t.Context()
			at := time.Now()
			want := outbox.NewJobID()
			calls := 0
			r.Producer.putter = putFunc(func(ctx context.Context, name, payload string, got time.Time) (outbox.JobID, error) {
				calls++
				if r.state.getTx(ctx) != tx || name != "finalize" || payload != "id" || !got.Equal(at) {
					t.Fatal("expected unchanged enqueue arguments and exact SQL transaction")
				}
				return want, nil
			})
			bound, err := r.BindTx(ctx, tx)
			if err != nil {
				t.Fatal(err)
			}
			otherBound, err := other.BindTx(ctx, tx)
			if err != nil {
				t.Fatal(err)
			}
			for name, bad := range map[string]context.Context{
				"no transaction":              ctx,
				"upstream transaction only":   r.state.withTx(ctx, tx),
				"other runtime binding":       otherBound,
				"replacement SQL transaction": r.state.withTx(bound, new(sql.Tx)),
			} {
				t.Run(name, func(t *testing.T) {
					_, err := r.Producer.Put(bad, "finalize", "id", at)
					if !errors.Is(err, ErrTransactionRequired) {
						t.Fatalf("expected ErrTransactionRequired, got %v", err)
					}
				})
			}
			if _, err := r.BindTx(bound, new(sql.Tx)); err == nil {
				t.Fatal("allowed a second transaction inside an existing bound transaction")
			}
			if _, err := r.BindTx(ctx, nil); !errors.Is(err, ErrTransactionRequired) {
				t.Fatalf("expected ErrTransactionRequired binding nil, got %v", err)
			}
			got, err := r.Producer.Put(bound, "finalize", "id", at)
			if err != nil || got != want || calls != 1 {
				t.Fatalf("put returned %v (%v); producer called %d times", got, err, calls)
			}
		})
	}
}

func TestNewRejectsInvalidConfiguration(t *testing.T) {
	for _, test := range []struct {
		driver string
		pool   *sql.DB
	}{{"postgres", new(sql.DB)}, {"mysql", nil}, {"sqlite", nil}} {
		if _, err := New(test.driver, test.pool); err == nil {
			t.Fatalf("accepted invalid config: %s", test.driver)
		}
	}
}

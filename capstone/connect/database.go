package connect

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/mq"
	"github.com/muratcanozdemir/data_structures/capstone/sqldb"
)

// Shared is a database that several applications work in: what one commits,
// the others see, and they are integrated by agreeing on its tables. It is safe
// for concurrent use.
type Shared struct{ db *sqldb.DB }

// Share lets applications share a database. The caller still closes it.
func Share(db *sqldb.DB) Shared { return Shared{db} }

const attempts = 100

// ANCHOR: shared

// Do runs work in a serializable transaction: it sees the database as if nobody
// else were at work, and if somebody was in its way it is run again from the
// start. So work must do nothing but read and write through the transaction.
func (s Shared) Do(work func(*sqldb.Txn) error) error {
	var err error
	for range attempts {
		tx := s.db.Begin(true)
		if err = work(tx); err == nil {
			err = tx.Commit()
		}
		tx.Rollback()
		if !errors.Is(err, sqldb.ErrConflict) {
			return err
		}
	}
	return err
}

// ANCHOR_END: shared

// quote writes a string as SQL text.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// Outbox is a channel adapter for an application that keeps its data in a
// database and knows nothing of the broker. The application puts the messages
// it wants sent into a table, in the transaction that changes its data, so that
// neither happens without the other; Drain sends them.
type Outbox struct{ shared Shared }

// NewOutbox makes the tables, if they are not there yet.
func NewOutbox(shared Shared) (Outbox, error) {
	err := shared.Do(func(tx *sqldb.Txn) error {
		if _, err := tx.Exec("SELECT * FROM outbox_state"); err == nil {
			return nil
		}
		for _, statement := range []string{
			"CREATE TABLE outbox (id INT PRIMARY KEY, topic TEXT, msgkey TEXT, value TEXT)",
			// The name tells this table's numbers from those of another made
			// before it, which the broker would take for the same ones.
			"CREATE TABLE outbox_state (id INT PRIMARY KEY, next INT, name TEXT)",
			"INSERT INTO outbox_state VALUES (1, 1, " + quote(rand.Text()) + ")",
		} {
			if _, err := tx.Exec(statement); err != nil {
				return err
			}
		}
		return nil
	})
	return Outbox{shared}, err
}

func (o Outbox) state(tx *sqldb.Txn) (next int64, name string, err error) {
	result, err := tx.Exec("SELECT next, name FROM outbox_state WHERE id = 1")
	if err != nil {
		return 0, "", err
	}
	if len(result.Rows) != 1 {
		return 0, "", errors.New("connect: the outbox has lost its state")
	}
	next, _ = result.Rows[0][0].(int64)
	name, _ = result.Rows[0][1].(string)
	return next, name, nil
}

// ANCHOR: add

// Add puts a message in the outbox as part of the application's transaction.
func (o Outbox) Add(tx *sqldb.Txn, topic, key, value string) error {
	next, _, err := o.state(tx)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(fmt.Sprintf("INSERT INTO outbox VALUES (%d, %s, %s, %s)",
		next, quote(topic), quote(key), quote(value))); err != nil {
		return err
	}
	_, err = tx.Exec(fmt.Sprintf("UPDATE outbox_state SET next = %d WHERE id = 1", next+1))
	return err
}

// Drain sends what is in the outbox, in the order it was put there, and takes
// out what the broker has stored. A message sent twice, after a stop between
// the two, is stored once.
func (o Outbox) Drain(ctx context.Context, client *mq.Client) (n int, err error) {
	for {
		var waiting [][]sqldb.Value
		var name string
		err := o.shared.Do(func(tx *sqldb.Txn) (err error) {
			if _, name, err = o.state(tx); err != nil {
				return err
			}
			result, err := tx.Exec("SELECT id, topic, msgkey, value FROM outbox ORDER BY id LIMIT 100")
			waiting = result.Rows
			return err
		})
		if err != nil || len(waiting) == 0 {
			return n, err
		}
		for _, row := range waiting {
			id, _ := row[0].(int64)
			topic, _ := row[1].(string)
			key, _ := row[2].(string)
			value, _ := row[3].(string)
			_, err := client.Produce(ctx, topic, mq.Publication{Producer: "outbox/" + name, Seq: uint64(id), Key: key, Value: value})
			if err != nil && !mq.Conflict(err) {
				return n, err
			}
			if err := o.shared.Do(func(tx *sqldb.Txn) error {
				_, err := tx.Exec(fmt.Sprintf("DELETE FROM outbox WHERE id = %d", id))
				return err
			}); err != nil {
				return n, err
			}
			n++
			moved.Inc("from_database")
		}
	}
}

// ANCHOR_END: add

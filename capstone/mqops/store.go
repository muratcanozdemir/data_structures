package mqops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/broker"
	"github.com/muratcanozdemir/data_structures/capstone/mq"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// Stored is a message as the store saw it.
type Stored struct {
	Topic     string         `json:"topic"`
	Partition int            `json:"partition"`
	Message   broker.Message `json:"message"`
	// Seen is when the store took it in.
	Seen time.Time `json:"seen"`
}

// Store keeps a copy of the messages of some topics in a file, to be searched
// after the broker has trimmed or purged them. It reads by offset and belongs to
// no group, so it takes nothing from the consumers.
type Store struct {
	client *mq.Client
	topics map[string]int // name -> partitions
	now    func() time.Time

	mu       sync.Mutex
	log      *record.Log
	messages []Stored
	next     map[string]uint64 // topic/partition -> the first offset not stored
}

func place(topic string, partition int) string { return fmt.Sprintf("%s/%d", topic, partition) }

// OpenStore opens the store kept in the file at path, for these topics and
// their partitions.
func OpenStore(client *mq.Client, path string, topics map[string]int) (*Store, error) {
	log, records, err := record.Open(path)
	if err != nil {
		return nil, err
	}
	s := &Store{client: client, topics: topics, now: time.Now, log: log, next: map[string]uint64{}}
	for _, data := range records {
		var m Stored
		if err := json.Unmarshal(data, &m); err != nil {
			return nil, errors.Join(err, log.Close())
		}
		s.keep(m)
	}
	return s, nil
}

func (s *Store) keep(m Stored) {
	s.messages = append(s.messages, m)
	s.next[place(m.Topic, m.Partition)] = m.Message.Offset + 1
}

// ANCHOR: collect

// Collect takes in what is new, expired messages among them, and returns how
// many there were. Each is on disk before the store counts it as taken, so a
// crash neither loses one nor stores it twice.
func (s *Store) Collect(ctx context.Context) (n int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for topic, partitions := range s.topics {
		for p := range partitions {
			messages, err := s.client.Fetch(ctx, topic, p, s.next[place(topic, p)], 500, true)
			if err != nil {
				return n, err
			}
			for _, message := range messages {
				m := Stored{topic, p, message, s.now().UTC()}
				data, err := json.Marshal(m)
				if err != nil {
					return n, err
				}
				if err := s.log.Append(data); err != nil {
					return n, err
				}
				s.keep(m)
				stored.Inc()
				n++
			}
		}
	}
	return n, nil
}

// ANCHOR_END: collect

// Find returns the stored messages that match, in the order they were taken in.
func (s *Store) Find(match func(Stored) bool) (out []Stored) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.messages {
		if match(m) {
			out = append(out, m)
		}
	}
	return out
}

// Close closes the file.
func (s *Store) Close() error { return s.log.Close() }

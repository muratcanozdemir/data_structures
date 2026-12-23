package connect

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/mq"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// A transfer file holds one message to a line, as JSON.
const (
	ending  = ".jsonl"
	done    = ".done" // added to the name of a file that has been imported
	maxLine = 1 << 20
)

type line struct {
	Key     string            `json:"key"`
	Value   string            `json:"value"`
	Headers map[string]string `json:"headers,omitempty"`
}

// ANCHOR: export

// Export writes what is new in a topic to files in dir, and returns how many
// messages that was. Each file is named for its partition and the offsets it
// covers, and appears whole or not at all, so the names alone say where to go
// on after a stop.
func Export(ctx context.Context, client *mq.Client, topic string, partitions int, dir string) (n int, err error) {
	// What an export cut short by a crash was writing is written again. One
	// export at a time works in a directory.
	transfer := func(name string) bool { return strings.HasSuffix(name, ending) }
	if err := record.RemoveTemporariesIn(disk.OS, dir, transfer); err != nil {
		return 0, err
	}
	next, err := exported(dir)
	if err != nil {
		return 0, err
	}
	for p := range partitions {
		for {
			messages, err := client.Fetch(ctx, topic, p, next[p], 500, false)
			if err != nil {
				return n, err
			}
			if len(messages) == 0 {
				break
			}
			var data bytes.Buffer
			encoder := json.NewEncoder(&data)
			for _, m := range messages {
				if err := encoder.Encode(line{m.Key, m.Value, m.Headers}); err != nil {
					return n, err
				}
			}
			end := messages[len(messages)-1].Offset + 1
			name := fmt.Sprintf("%d-%020d-%020d%s", p, messages[0].Offset, end, ending)
			if err := record.WriteFile(filepath.Join(dir, name), data.Bytes()); err != nil {
				return n, err
			}
			next[p], n = end, n+len(messages)
			moved.Add(float64(len(messages)), "to_file")
		}
	}
	return n, nil
}

// ANCHOR_END: export

// exported reads from the file names how far each partition has been written.
func exported(dir string) (map[int]uint64, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	next := map[int]uint64{}
	for _, entry := range entries {
		var p int
		var first, end uint64
		name := strings.TrimSuffix(entry.Name(), done)
		if _, err := fmt.Sscanf(name, "%d-%d-%d"+ending, &p, &first, &end); err == nil && strings.HasSuffix(name, ending) {
			next[p] = max(next[p], end)
		}
	}
	return next, nil
}

// ANCHOR: import

// Import sends the messages of every file in dir ending in .jsonl to a topic,
// in the order of the names, and renames each file done. A file must be put in
// place whole, by renaming it there. One that was half sent when the importer
// stopped is sent again, and the broker stores each of its lines once: they are
// numbered under a name that includes a digest of the file.
func Import(ctx context.Context, client *mq.Client, dir, topic string) (n int, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	var names []string
	for _, entry := range entries {
		if entry.Type().IsRegular() && strings.HasSuffix(entry.Name(), ending) {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	for _, name := range names {
		path := filepath.Join(dir, name)
		sent, err := importFile(ctx, client, path, topic)
		n += sent
		if err != nil {
			return n, fmt.Errorf("connect: %s: %w", name, err)
		}
		if err := os.Rename(path, path+done); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return n, err
		}
	}
	return n, nil
}

// ANCHOR_END: import

func importFile(ctx context.Context, client *mq.Client, path, topic string) (n int, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	// Every line is read before any is sent, so that a bad file sends nothing.
	var lines []line
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(nil, maxLine)
	for scanner.Scan() {
		var l line
		if len(bytes.TrimSpace(scanner.Bytes())) == 0 {
			continue
		}
		if err := json.Unmarshal(scanner.Bytes(), &l); err != nil {
			return 0, fmt.Errorf("line %d: %w", len(lines)+1, err)
		}
		lines = append(lines, l)
	}
	if err := scanner.Err(); err != nil {
		return 0, err
	}
	sum := sha256.Sum256(data)
	producer := fmt.Sprintf("file/%s/%x", filepath.Base(path), sum[:8])
	for i, l := range lines {
		_, err := client.Produce(ctx, topic, mq.Publication{Producer: producer, Seq: uint64(i + 1),
			Key: l.Key, Value: l.Value, Headers: l.Headers})
		if err != nil && !mq.Conflict(err) {
			return n, err
		}
		n++
		moved.Inc("from_file")
	}
	return n, nil
}

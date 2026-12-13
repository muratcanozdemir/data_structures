package pagedb

import (
	"encoding/binary"
	"hash/crc32"
	"maps"
	"slices"
)

// Stats says what recovery did when the store was opened.
type Stats struct {
	Redone   int // changes repeated on pages that had missed them
	Undone   int // updates of unfinished transactions taken back
	Losers   int // transactions that were unfinished
	Repaired int // torn pages restored from the journal
}

// master reads the position of the last checkpoint. A crash may tear it, and
// recovery then starts at the beginning of the log.
func readMaster(file File) (lsn, error) {
	var data [12]byte
	if _, err := file.ReadAt(data[:], 0); err != nil {
		return 0, ignoreEOF(err)
	}
	if crc32.ChecksumIEEE(data[:8]) != binary.BigEndian.Uint32(data[8:]) {
		return 0, nil
	}
	return lsn(binary.BigEndian.Uint64(data[:])), nil
}

func writeMaster(file File, at lsn) error {
	data := binary.BigEndian.AppendUint64(nil, uint64(at))
	data = binary.BigEndian.AppendUint32(data, crc32.ChecksumIEEE(data))
	if _, err := file.WriteAt(data, 0); err != nil {
		return err
	}
	return file.Sync()
}

type logged struct {
	at     lsn
	record *logRecord
}

// recover brings the pages back to what the log says, in the three passes of
// ARIES, and leaves the changes of committed transactions only.
func (db *DB) recover(records []logged, checkpoint lsn) error {
	// Analysis: who was unfinished, and which pages may be behind.
	losers := map[uint64]*Txn{}
	dirty := map[uint32]lsn{}
	note := func(id uint32, at lsn) {
		if _, ok := dirty[id]; !ok {
			dirty[id] = at
		}
	}
	txn := func(id uint64) *Txn {
		if losers[id] == nil {
			losers[id] = &Txn{db: db, id: id}
		}
		db.nextTxn = max(db.nextTxn, id+1)
		return losers[id]
	}
	for _, l := range records {
		if l.at < checkpoint {
			continue
		}
		switch r := l.record; r.Type {
		case recCheckpoint:
			if l.at == checkpoint {
				db.nextTxn = max(db.nextTxn, r.NextTxn)
				for _, e := range r.Txns {
					t := txn(e.ID)
					t.last, t.undoNext = e.Last, e.UndoNext
				}
				for _, e := range r.Dirty {
					note(e.Page, e.Rec)
				}
			}
		case recUpdate:
			t := txn(r.Txn)
			t.last, t.undoNext = l.at, l.at
			note(r.Page, l.at)
		case recCompensate:
			t := txn(r.Txn)
			t.last, t.undoNext = l.at, r.UndoNext
			note(r.Page, l.at)
		case recStructure:
			for _, image := range r.Pages {
				note(image.ID, l.at)
			}
		case recCommit, recEnd:
			txn(r.Txn)
			delete(losers, r.Txn)
		}
	}

	// Redo: repeat history, including what will be undone next.
	redo := func(id uint32, at lsn, apply func(*page)) error {
		if rec, ok := dirty[id]; !ok || at < rec {
			return nil
		}
		f, err := db.pool.get(id)
		if err != nil {
			return err
		}
		defer f.release()
		if f.page.LSN < at {
			apply(f.page)
			f.changed(at)
			db.stats.Redone++
		}
		return nil
	}
	for _, l := range records {
		var err error
		switch r := l.record; r.Type {
		case recUpdate, recCompensate:
			err = redo(r.Page, l.at, func(p *page) { p.set(r.Key, r.New, r.HasNew) })
		case recStructure:
			for _, image := range r.Pages {
				if err == nil {
					err = redo(image.ID, l.at, func(p *page) {
						*p = image.Page
						p.fix()
					})
				}
			}
		}
		if err != nil {
			return err
		}
	}

	// Undo: take back the unfinished transactions, newest change first.
	db.stats.Losers = len(losers)
	for len(losers) > 0 {
		var next *Txn
		for _, id := range slices.Sorted(maps.Keys(losers)) {
			if next == nil || losers[id].undoNext > next.undoNext {
				next = losers[id]
			}
		}
		if next.undoNext == 0 {
			if _, err := db.log.append(&logRecord{Type: recEnd, Txn: next.id, Prev: next.last}); err != nil {
				return err
			}
			delete(losers, next.id)
			continue
		}
		undone, err := next.undo()
		if err != nil {
			return err
		}
		if undone {
			db.stats.Undone++
		}
	}
	return db.log.flush(lsn(db.log.written) + lsn(len(db.log.buffer)))
}

// undo takes one step back along the transaction's records.
func (t *Txn) undo() (bool, error) {
	r, err := t.db.log.read(t.undoNext)
	if err != nil {
		return false, err
	}
	if r.Type == recCompensate { // already undone, before a crash
		t.undoNext = r.UndoNext
		return false, nil
	}
	// The key may have moved to another page since, so look for it again.
	return true, t.apply(&logRecord{Type: recCompensate, Key: r.Key,
		New: r.Old, HasNew: r.HadOld, UndoNext: r.Prev})
}

package discovery

import (
	"bytes"
	"errors"
	"io/fs"
	"time"
)

// readResult is what one pass over a range of a file found.
type readResult struct {
	// Next is the offset of the first byte not consumed: the start of an incomplete trailing line, or the end
	// of the range when it ended on a newline.
	Next int64
	// Discarding says the range ended inside a line that was too long to keep, so the next read must drop
	// everything up to its first newline.
	Discarding bool
	// Bytes is how many bytes were read, and TooLong how many lines were skipped for their length.
	Bytes   int64
	TooLong int
}

// readLines reads the range [from, to) of a file and calls fn with each complete line, without its newline.
// A range that starts inside a line sets skipFirst, which drops everything up to the first newline. A line
// longer than MaxLineBytes is skipped. fn must not keep the slice.
func readLines(fsys FS, path string, from, to int64, skipFirst bool, fn func(line []byte)) (readResult, error) {
	res := readResult{Next: from}
	pos, skipping := from, skipFirst
	var carry []byte
	for pos < to {
		want := min(int64(ReadChunkBytes), to-pos)
		chunk, err := fsys.ReadRange(path, pos, int(want))
		if err != nil {
			return res, err
		}
		if len(chunk) == 0 {
			break // the file shrank under us
		}
		pos += int64(len(chunk))
		res.Bytes += int64(len(chunk))
		data := chunk
		if len(carry) > 0 {
			data = append(carry, chunk...)
		}
		start := 0
		for {
			idx := bytes.IndexByte(data[start:], '\n')
			if idx < 0 {
				break
			}
			line := data[start : start+idx]
			start += idx + 1
			if skipping {
				skipping = false
				continue
			}
			if len(line) > 0 {
				fn(line)
			}
		}
		rest := data[start:]
		switch {
		case skipping:
			carry = carry[:0] // dropping a line: nothing of it is kept
		case len(rest) > MaxLineBytes:
			res.TooLong++
			skipping = true
			carry = carry[:0]
		default:
			carry = append(carry[:0], rest...)
		}
	}
	res.Next = pos - int64(len(carry))
	res.Discarding = skipping && pos >= to
	if skipping {
		res.Next = pos
	}
	return res, nil
}

// tailFile follows the end of an append-only file: the first poll reads its last FirstReadBytes, and each
// later poll reads what was appended. It holds no file open between polls.
type tailFile struct {
	path   string
	inode  uint64
	size   int64
	off    int64
	primed bool
	skip   bool
	// lastPoll is when the file was last stat-ed.
	lastPoll time.Time
	// firstStart is where the first read began; 0 means the whole file was read.
	firstStart int64
}

// pollResult says what a poll of a tailFile found.
type pollResult struct {
	Exists bool
	// Reset says the file was replaced or truncated, so the state built from it must be dropped.
	Reset bool
	// Grew says new bytes were read.
	Grew bool
	// First says this poll made the first read.
	First   bool
	Bytes   int64
	TooLong int
}

// poll stats the file and feeds fn the complete lines appended since the last poll. A file that is gone
// reports Exists false and keeps its position.
func (t *tailFile) poll(fsys FS, now time.Time, fn func(line []byte)) (pollResult, error) {
	t.lastPoll = now
	info, err := fsys.Stat(t.path)
	if errors.Is(err, fs.ErrNotExist) {
		return pollResult{}, nil // a missing file is a normal answer: the session has none yet
	}
	if err != nil {
		return pollResult{}, err
	}
	res := pollResult{Exists: true}
	if t.primed && (info.Inode != t.inode || info.Size < t.off) {
		res.Reset = true
		t.primed, t.off, t.skip = false, 0, false
	}
	t.inode, t.size = info.Inode, info.Size
	if !t.primed {
		start := max(0, info.Size-FirstReadBytes)
		t.off, t.skip, t.firstStart = start, start > 0, start
		t.primed, res.First = true, true
	}
	if info.Size <= t.off {
		return res, nil
	}
	read, err := readLines(fsys, t.path, t.off, info.Size, t.skip, fn)
	if err != nil {
		return res, err
	}
	t.off, t.skip = read.Next, read.Discarding
	res.Grew, res.Bytes, res.TooLong = read.Bytes > 0, read.Bytes, read.TooLong
	return res, nil
}

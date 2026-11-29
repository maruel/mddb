// Builds bounded discovery indexes, streaming revisions, and verified canonical document layouts.

package content

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"unicode/utf8"

	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/storage/git"
)

// snapshotRevision retains a digest, canonical body offset, and bounded file/version identity, never
// body bytes or open descriptors. File identity also detects atomic imports that
// bypass repository transactions before retiring the workspace store.
type snapshotRevision struct {
	version   *git.FileVersion
	info      os.FileInfo
	revision  string
	bodyStart int64
}

// MaxSnapshotMetadataBytes bounds front matter and table metadata before decoding.
const MaxSnapshotMetadataBytes = 64 << 10

// PageSnapshot contains a bounded body window and its full canonical content revision.
// Revision excludes independently editable icon, cover, and table metadata.
type PageSnapshot struct {
	Node         Node
	Revision     string
	ContentBytes int64
	NextOffset   int64
}

// PageWindow projects one canonical mutation snapshot using the same content window as file reads.
func PageWindow(node *Node, limit int) (out PageSnapshot, err error) {
	if err := validateContentWindow(0, limit); err != nil {
		return out, err
	}
	out.Node = *node
	out.Revision = node.Revision
	out.ContentBytes = int64(len(node.Content))
	out.Node.Content, out.NextOffset, err = contentWindow(node.Content, 0, limit)
	return out, err
}

func validateContentWindow(offset int64, limit int) error {
	if offset < 0 || limit < 4 || limit > 64<<10 {
		return errors.New("invalid content window")
	}
	return nil
}

func contentWindow(body string, offset int64, limit int) (window string, next int64, err error) {
	if offset > 0 && body != "" && !utf8.RuneStart(body[0]) {
		return "", 0, errors.New("content offset splits UTF-8")
	}
	end := min(len(body), limit)
	for end > 0 && end < len(body) && !utf8.RuneStart(body[end]) {
		end--
	}
	if !utf8.ValidString(body[:end]) {
		return "", 0, errors.New("document is not valid UTF-8")
	}
	return body[:end], offset + int64(end), nil
}

// Revision hashes a canonical parsed title and exactly bodyBytes of body.
// The streaming primitive owns the prefix format, cancellation, length validation,
// and digest encoding for snapshots and conditional mutations.
func Revision(ctx context.Context, title string, body io.Reader, bodyBytes int64) (string, error) {
	if bodyBytes < 0 || bodyBytes == math.MaxInt64 {
		return "", errors.New("invalid canonical content length")
	}
	h := sha256.New()
	hashLength(h, int64(len(title)))
	_, _ = io.WriteString(h, title)
	hashLength(h, bodyBytes)
	r := io.LimitReader(body, bodyBytes+1)
	buf := make([]byte, min(int64(32<<10), bodyBytes+1))
	var read int64
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := r.Read(buf)
		if n > 0 {
			read += int64(n)
			_, _ = h.Write(buf[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	if read != bodyBytes {
		return "", errors.New("canonical content length changed")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashLength(h hash.Hash, n int64) {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(n)) //nolint:gosec // Lengths are validated nonnegative file sizes or string lengths.
	_, _ = h.Write(b[:])
}

// NodeSummaryPage contains only selected nodes; Total counts indexed identities.
type NodeSummaryPage struct {
	Nodes []*Node
	Total int
	Next  ksid.ID
}

// pageHeader reads bounded front matter and returns the unnormalized body offset.
// Summary readers do not need the potentially unbounded canonical blank-prefix scan.
func pageHeader(ctx context.Context, f *os.File) (parsed *page, bodyStart, fileSize int64, resultErr error) {
	st, err := f.Stat()
	if err != nil {
		return nil, 0, 0, err
	}
	r := bufio.NewReaderSize(f, 512)
	prefix, err := r.Peek(3)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, 0, 0, err
	}
	if !bytes.Equal(prefix, []byte("---")) {
		return ParseMarkdown(nil), 0, st.Size(), nil
	}
	var header []byte
	var pos int64
	lineStart := true
	for {
		if err := ctx.Err(); err != nil {
			return nil, 0, 0, err
		}
		line, e := r.ReadSlice('\n')
		if len(header)+len(line) > MaxSnapshotMetadataBytes {
			return nil, 0, 0, errors.New("page front matter exceeds snapshot limit")
		}
		if pos > 0 && lineStart && bytes.HasPrefix(line, []byte("---")) {
			header = append(header, []byte("---")...)
			pos += 3
			// Leave body normalization to cold content reads. Summary reads need
			// only front matter and must never scan an unbounded blank prefix.
			return ParseMarkdown(header), pos, st.Size(), nil
		}
		lineStart = len(line) > 0 && line[len(line)-1] == '\n'
		header = append(header, line...)
		pos += int64(len(line))
		if e == io.EOF {
			return ParseMarkdown(nil), 0, st.Size(), nil
		}
		if e != nil && !errors.Is(e, bufio.ErrBufferFull) {
			return nil, 0, 0, e
		}
	}
}

// canonicalBodyStart skips the body-leading newlines ParseMarkdown normalizes
// after a recognized closing delimiter. Call only when verifying a new file
// generation; continuation windows reuse the verified offset.
func canonicalBodyStart(ctx context.Context, f *os.File, start, size int64) (int64, error) {
	if start == 0 {
		return 0, nil
	} // A file without front matter keeps leading newlines.
	buf := make([]byte, min(int64(32<<10), size-start))
	for start < size {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		n, err := f.ReadAt(buf[:min(int64(len(buf)), size-start)], start)
		if err != nil {
			return 0, err
		}
		for i, b := range buf[:n] {
			if b != '\n' {
				return start + int64(i), nil
			}
		}
		start += int64(n)
	}
	return start, nil
}

func insertID(ids []ksid.ID, id ksid.ID) []ksid.ID {
	at, ok := slices.BinarySearch(ids, id)
	if ok {
		return ids
	}
	return slices.Insert(ids, at, id)
}
func removeID(ids []ksid.ID, id ksid.ID) []ksid.ID {
	at, ok := slices.BinarySearch(ids, id)
	if !ok {
		return ids
	}
	return slices.Delete(ids, at, at+1)
}

// nodePathIndex builds private maps before publication. An ancestry-only legacy
// scan has nil discovery maps and cannot withdraw the published bounded index.
type nodePathIndex struct {
	parents      map[ksid.ID]ksid.ID
	children     map[ksid.ID][]ksid.ID
	discoverable map[ksid.ID]struct{}
}

func newNodePathIndex(discovery bool) *nodePathIndex {
	out := &nodePathIndex{parents: make(map[ksid.ID]ksid.ID)}
	if discovery {
		out.children = make(map[ksid.ID][]ksid.ID)
		out.discoverable = make(map[ksid.ID]struct{})
	}
	return out
}

// scan indexes the node directories of the workspace directory dir; a missing
// directory holds none.
func (idx *nodePathIndex) scan(check func() error, dir string) error {
	// files holds the presence of index.md, metadata.json and data.jsonl.
	type nodeDir struct {
		id    ksid.ID
		files [3]bool
	}
	dirs := map[string]*nodeDir{".": {}}
	var order []*nodeDir
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			if p == dir && errors.Is(err, fs.ErrNotExist) {
				return fs.SkipAll
			}
			return err
		}
		if err := check(); err != nil {
			return err
		}
		if p == dir {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		parent := dirs[path.Dir(rel)]
		if e.IsDir() {
			id, err := ksid.Parse(e.Name())
			if parent == nil || err != nil {
				return fs.SkipDir
			}
			idx.parents[id] = parent.id
			if idx.children != nil {
				idx.children[parent.id] = insertID(idx.children[parent.id], id)
			}
			n := &nodeDir{id: id}
			dirs[rel] = n
			order = append(order, n)
			return nil
		}
		if parent != nil && parent.id != 0 {
			switch e.Name() {
			case "index.md":
				parent.files[0] = true
			case "metadata.json":
				parent.files[1] = true
			case "data.jsonl":
				parent.files[2] = true
			}
		}
		return nil
	})
	if err != nil || idx.discoverable == nil {
		return err
	}
	for _, n := range order {
		if classifyNode(n.files[0], n.files[1], n.files[2]) != "" {
			idx.discoverable[n.id] = struct{}{}
		}
	}
	return nil
}

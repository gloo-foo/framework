package gloo

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/afero"
)

// Entry is one file, directory or other object of a [Walk].
type Entry struct {
	Info  fs.FileInfo
	Path  File  // the path of the parent joined with the name; the root as it was given
	Depth Depth // the number of steps below the root, which has the depth 0
}

// Depth is a number of steps below the root of a [Walk].
type Depth int

// Walk is a Source of the entries of a directory tree.
//
//   - W1: The first entry is Root. The entries of a directory come directly after the
//     directory, in the byte order of their names.
//   - W2: Descend selects the directories whose entries are a part of the output.
//     A nil Descend selects each directory.
//   - W3: A symbolic link is an entry of its own, and the walk does not go through it.
//     With IsRootFollowed, Root is the target of its link, if the target exists.
//   - W4: A failure to read an entry or a directory does not stop the walk. The
//     errors come after the last entry, in the order of the walk.
type Walk struct {
	Fs             afero.Fs
	Descend        func(Entry) bool
	Root           File
	IsRootFollowed bool
}

// Stream starts the walk.
func (w Walk) Stream(ctx context.Context) Stream[Entry] {
	return Generate(ctx, func(_ context.Context, send func(Entry) bool, sendErr func(error)) {
		var errs []error
		fail := func(err error) { errs = append(errs, err) }
		if info, err := w.rootInfo(); err != nil {
			fail(err)
		} else {
			w.visit(Entry{Info: info, Path: w.Root}, send, fail)
		}
		for _, err := range errs {
			sendErr(err)
		}
	})
}

// rootInfo describes the root, or the target of its link.
func (w Walk) rootInfo() (fs.FileInfo, error) {
	target, err := w.Fs.Stat(string(w.Root))
	linked, hasLinks := w.Fs.(afero.Lstater)
	if !hasLinks || w.IsRootFollowed && err == nil {
		return target, err
	}
	info, _, err := linked.LstatIfPossible(string(w.Root))
	return info, err
}

// visit sends the entry and the entries below it. Once the consumer has stopped, it
// reads no more directories.
func (w Walk) visit(entry Entry, send func(Entry) bool, fail func(error)) {
	if !send(entry) || !w.isDescended(entry) {
		return
	}
	children, err := afero.ReadDir(w.Fs, string(entry.Path))
	if err != nil {
		fail(err)
	}
	for _, info := range children {
		w.visit(entry.child(info), send, fail)
	}
}

// isDescended reports whether the entries of entry are a part of the walk.
func (w Walk) isDescended(entry Entry) bool {
	return entry.Info.IsDir() && (w.Descend == nil || w.Descend(entry))
}

// child returns the entry of an object in the directory e.
func (e Entry) child(info fs.FileInfo) Entry {
	path := string(e.Path)
	if path != "" && !os.IsPathSeparator(path[len(path)-1]) {
		path += string(filepath.Separator)
	}
	return Entry{Info: info, Path: File(path + info.Name()), Depth: e.Depth + 1}
}

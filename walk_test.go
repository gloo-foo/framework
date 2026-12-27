package gloo_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/spf13/afero"

	gloo "github.com/gloo-foo/framework"
)

// tree returns a filesystem in memory with the given files.
func tree(t *testing.T, files ...gloo.File) afero.Fs {
	t.Helper()
	memory := afero.NewMemMapFs()
	for _, file := range files {
		if err := afero.WriteFile(memory, string(file), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return memory
}

// walked returns "<depth> <path>" for each entry of the walk, and its errors.
func walked(t *testing.T, walk gloo.Walk) ([]string, []error) {
	t.Helper()
	var entries []string
	var errs []error
	for item := range walk.Stream(t.Context()).Chan() {
		if item.Error != nil {
			errs = append(errs, item.Error)
			continue
		}
		entries = append(entries, fmt.Sprintf("%d %s", item.Value.Depth, item.Value.Path))
	}
	return entries, errs
}

func TestWalk(t *testing.T) {
	memory := tree(t, "/r/b/z", "/r/b/c/y", "/r/a", "/r/b.x", "/r/B")
	for _, tt := range []struct {
		descend func(gloo.Entry) bool
		name    string
		root    gloo.File
		want    []string
	}{
		{
			name: "W1 parents first, names in byte order", root: "/r",
			want: []string{"0 /r", "1 /r/B", "1 /r/a", "1 /r/b", "2 /r/b/c", "3 /r/b/c/y", "2 /r/b/z", "1 /r/b.x"},
		},
		{name: "W1 a root with a separator", root: "/r/b/c/", want: []string{"0 /r/b/c/", "1 /r/b/c/y"}},
		{name: "W1 the root of the filesystem", root: "/", want: []string{"0 /", "1 /r"}, descend: func(e gloo.Entry) bool { return e.Depth < 1 }},
		{name: "W1 a file", root: "/r/a", want: []string{"0 /r/a"}},
		{
			name: "W2 a limit", root: "/r", descend: func(e gloo.Entry) bool { return e.Depth < 1 },
			want: []string{"0 /r", "1 /r/B", "1 /r/a", "1 /r/b", "1 /r/b.x"},
		},
		{
			name: "W2 a directory by name", root: "/r", descend: func(e gloo.Entry) bool { return e.Info.Name() != "c" },
			want: []string{"0 /r", "1 /r/B", "1 /r/a", "1 /r/b", "2 /r/b/c", "2 /r/b/z", "1 /r/b.x"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, errs := walked(t, gloo.Walk{Fs: memory, Root: tt.root, Descend: tt.descend})
			if !slices.Equal(got, tt.want) || errs != nil {
				t.Errorf("got %q, %v, want %q", got, errs, tt.want)
			}
		})
	}
}

// TestWalk_EmptyRoot checks that the filesystem decides whether an empty root exists.
// It does below a base path, and it does not in the operating system.
func TestWalk_EmptyRoot(t *testing.T) {
	based := afero.NewBasePathFs(tree(t, "/r/a", "/r/b"), "/r")
	got, errs := walked(t, gloo.Walk{Fs: based})
	if want := []string{"0 ", "1 a", "1 b"}; !slices.Equal(got, want) || errs != nil {
		t.Errorf("got %q, %v, want %q", got, errs, want)
	}
	got, errs = walked(t, gloo.Walk{Fs: afero.NewOsFs()})
	if got != nil || len(errs) != 1 || !errors.Is(errs[0], fs.ErrNotExist) {
		t.Errorf("got %q, %v, want one error", got, errs)
	}
}

func TestWalk_DescendIsForDirectories(t *testing.T) {
	var asked []string
	walked(t, gloo.Walk{Fs: tree(t, "/r/d/f"), Root: "/r", Descend: func(e gloo.Entry) bool {
		asked = append(asked, string(e.Path))
		return true
	}})
	if want := []string{"/r", "/r/d"}; !slices.Equal(asked, want) {
		t.Errorf("got %q, want %q", asked, want)
	}
}

func TestWalk_RelativeRoot(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("f", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	got, errs := walked(t, gloo.Walk{Fs: afero.NewOsFs(), Root: "."})
	if want := []string{"0 .", "1 ./f"}; !slices.Equal(got, want) || errs != nil {
		t.Errorf("got %q, %v, want %q", got, errs, want)
	}
}

// onlyFs hides each method of a filesystem that is not a part of afero.Fs.
type onlyFs struct{ afero.Fs }

func TestWalk_Links(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "d", "e"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(
		os.Symlink("e", filepath.Join(dir, "d", "in")),
		os.Symlink("d", filepath.Join(dir, "link")),
		os.Symlink("none", filepath.Join(dir, "broken")),
	); err != nil {
		t.Fatal(err)
	}
	link := gloo.File(filepath.Join(dir, "link"))
	broken := gloo.File(filepath.Join(dir, "broken"))
	content := []string{"0 " + string(link), "1 " + string(link) + "/e", "1 " + string(link) + "/in"}
	for _, tt := range []struct {
		name string
		walk gloo.Walk
		want []string
	}{
		{name: "W3 a link", walk: gloo.Walk{Fs: afero.NewOsFs(), Root: link}, want: content[:1]},
		{name: "W3 its target", walk: gloo.Walk{Fs: afero.NewOsFs(), Root: link, IsRootFollowed: true}, want: content},
		{name: "W3 a broken link", walk: gloo.Walk{Fs: afero.NewOsFs(), Root: broken}, want: []string{"0 " + string(broken)}},
		{name: "W3 no target", walk: gloo.Walk{Fs: afero.NewOsFs(), Root: broken, IsRootFollowed: true}, want: []string{"0 " + string(broken)}},
		{name: "W3 a filesystem without links", walk: gloo.Walk{Fs: onlyFs{afero.NewOsFs()}, Root: link}, want: content},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got, errs := walked(t, tt.walk); !slices.Equal(got, tt.want) || errs != nil {
				t.Errorf("got %q, %v, want %q", got, errs, tt.want)
			}
		})
	}
}

// lockedFs fails to open the paths that it holds.
type lockedFs struct {
	afero.Fs
	locked map[string]error
}

func (l lockedFs) Open(name string) (afero.File, error) {
	if err := l.locked[name]; err != nil {
		return nil, err
	}
	return l.Fs.Open(name)
}

func TestWalk_Errors(t *testing.T) {
	first, second := errors.New("first"), errors.New("second")
	locked := lockedFs{
		Fs:     tree(t, "/r/a/x", "/r/b/x", "/r/c/x"),
		locked: map[string]error{"/r/a": first, "/r/b": second},
	}
	got, errs := walked(t, gloo.Walk{Fs: locked, Root: "/r"})
	if want := []string{"0 /r", "1 /r/a", "1 /r/b", "1 /r/c", "2 /r/c/x"}; !slices.Equal(got, want) {
		t.Errorf("W4: got %q, want %q", got, want)
	}
	if want := []error{first, second}; !slices.Equal(errs, want) {
		t.Errorf("W4: got the errors %v, want %v", errs, want)
	}
}

func TestWalk_NoRoot(t *testing.T) {
	for _, isFollowed := range []bool{false, true} {
		got, errs := walked(t, gloo.Walk{Fs: afero.NewMemMapFs(), Root: "/none", IsRootFollowed: isFollowed})
		if got != nil || len(errs) != 1 || !errors.Is(errs[0], fs.ErrNotExist) {
			t.Errorf("got %q, %v, want one fs.ErrNotExist", got, errs)
		}
	}
}

func TestWalk_StopsWithItsConsumer(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	opened := 0
	walk := gloo.Walk{Fs: tree(t, "/r/a/x", "/r/b/x", "/r/c/x"), Root: "/r", Descend: func(gloo.Entry) bool {
		opened++
		if opened == 2 {
			cancel()
		}
		return true
	}}
	_, err := gloo.Collect(t.Context(), walk.Stream(ctx))
	if !errors.Is(err, context.Canceled) || opened != 2 {
		t.Errorf("got %v after %d directories, want context.Canceled after 2", err, opened)
	}
}

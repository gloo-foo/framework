package patterns_test

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	gloo "github.com/gloo-foo/framework"
	"github.com/gloo-foo/framework/patterns"
)

// itemsOf returns the letters of text as items. The digit after a letter is
// not a part of the order, so it tells equal items apart.
func itemsOf(text string) gloo.Source[string] { return gloo.SliceSource(strings.Fields(text)) }

func byLetter(a, b string) int { return cmp.Compare(a[0], b[0]) }

// show writes a pair as "left=right", with "-" for no partner.
func show(p patterns.Pair[string]) string {
	left, right := p.Left, p.Right
	if !p.HasLeft {
		left += "-"
	}
	if !p.HasRight {
		right += "-"
	}
	return left + "=" + right
}

// aligned returns the output of Align before its first error, and that error.
func aligned(t *testing.T, left, right gloo.Source[string]) (string, error) {
	t.Helper()
	var pairs []string
	var failure error
	for item := range gloo.From(t.Context(), left, patterns.Align(byLetter, right)).Chan() {
		if failure != nil {
			t.Fatalf("output after the error %v", failure)
		}
		if failure = item.Error; failure == nil {
			pairs = append(pairs, show(item.Value))
		}
	}
	return strings.Join(pairs, " "), failure
}

func TestAlign(t *testing.T) {
	tests := []struct {
		err                     error
		name, left, right, want string
	}{
		{name: "no items"},
		{name: "G1 only left", left: "a b", want: "a=- b=-"},
		{name: "G1 only right", right: "a b", want: "-=a -=b"},
		{name: "G1 mixed", left: "a c d", right: "b c e", want: "a=- -=b c=c d=- -=e"},
		{
			name:  "G1 equal items are pairs in order",
			left:  "a1 a2 a3 b",
			right: "a4 a5 c",
			want:  "a1=a4 a2=a5 a3=- b=- -=c",
		},
		{name: "G1 more on the right", left: "a1", right: "a2 a3", want: "a1=a2 -=a3"},
		{name: "G2 same other order", left: "b a", right: "b a", want: "b=b a=a"},
		{name: "G2 left out of order", left: "b a", right: "c", want: "b=-", err: patterns.ErrOrder},
		{name: "G2 right out of order", left: "c", right: "b a", want: "-=b", err: patterns.ErrOrder},
		{name: "G2 the late item itself has no partner", left: "b a", right: "b", want: "b=b", err: patterns.ErrOrder},
		{name: "G2 the late item has a partner", left: "a c b", right: "c b", want: "a=- c=c", err: patterns.ErrOrder},
		{name: "G2 only the right one is late", left: "a c d", right: "c b", want: "a=- c=c", err: patterns.ErrOrder},
		{
			name:  "G2 the other input is late, not this item",
			left:  "a b",
			right: "d c",
			want:  "a=- b=- -=d",
			err:   patterns.ErrOrder,
		},
		{name: "G2 a late pair before the first single", left: "b a c", right: "b a", want: "b=b a=a c=-"},
		{name: "G2 equal items are in order", left: "a a", right: "b", want: "a=- a=- -=b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := aligned(t, itemsOf(tt.left), itemsOf(tt.right))
			if got != tt.want || !errors.Is(err, tt.err) {
				t.Errorf("Align(%q, %q) = %q, %v, want %q, %v", tt.left, tt.right, got, err, tt.want, tt.err)
			}
		})
	}
}

// failing sends its items and then its error.
type failing struct {
	err   error
	items []string
}

func (f failing) Stream(ctx context.Context) gloo.Stream[string] {
	return gloo.Generate(ctx, func(_ context.Context, send func(string) bool, sendErr func(error)) {
		for _, item := range f.items {
			send(item)
		}
		sendErr(f.err)
	})
}

func TestAlign_ErrorOfAnInput(t *testing.T) {
	wrong := errors.New("wrong")
	broken := failing{items: []string{"b"}, err: wrong}
	tests := []struct {
		name        string
		left, right gloo.Source[string]
		want        string
	}{
		{name: "left, with items left on the right", left: broken, right: itemsOf("a c d"), want: "-=a b=-"},
		{name: "right, with items left on the left", left: itemsOf("a c d"), right: broken, want: "a=- -=b"},
		{name: "left, after the right one ended", left: broken, right: itemsOf("a"), want: "-=a b=-"},
		{name: "right, after the left one ended", left: itemsOf("a"), right: broken, want: "a=- -=b"},
		{name: "left, at once", left: failing{err: wrong}, right: itemsOf("a")},
		{name: "right, at once", left: itemsOf("a"), right: failing{err: wrong}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := aligned(t, tt.left, tt.right)
			if got != tt.want || !errors.Is(err, wrong) {
				t.Errorf("got %q, %v, want %q, %v", got, err, tt.want, wrong)
			}
		})
	}
}

// endless sends the item without an end, or waits without an end if the item
// is empty. It closes stopped when it stops.
type endless struct {
	stopped chan struct{}
	item    string
}

func (e endless) Stream(ctx context.Context) gloo.Stream[string] {
	return gloo.Generate(ctx, func(ctx context.Context, send func(string) bool, _ func(error)) {
		defer close(e.stopped)
		for e.item != "" && send(e.item) {
			continue
		}
		<-ctx.Done()
	})
}

func TestAlign_StopsBothInputs(t *testing.T) {
	tests := []struct {
		name, left, right string
		take              patterns.Count
	}{
		{name: "both send", left: "a", right: "a", take: 3},
		{name: "the left one waits", right: "a"},
		{name: "the right one waits", left: "a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			left := endless{item: tt.left, stopped: make(chan struct{})}
			right := endless{item: tt.right, stopped: make(chan struct{})}
			out := gloo.From(t.Context(), left, patterns.Align(byLetter, right))
			for range tt.take {
				if item := <-out.Chan(); item.Error != nil || show(item.Value) != "a=a" {
					t.Errorf("got %v", item)
				}
			}
			out.Discard()
			waitClosed(t, left.stopped, "left")
			waitClosed(t, right.stopped, "right")
		})
	}
}

// TestAlign_ErrorStopsTheOtherInput covers G4 for an output that ends early.
func TestAlign_ErrorStopsTheOtherInput(t *testing.T) {
	right := endless{item: "c", stopped: make(chan struct{})}
	got, err := aligned(t, itemsOf("b a"), right)
	if got != "b=-" || !errors.Is(err, patterns.ErrOrder) {
		t.Errorf("got %q, %v", got, err)
	}
	waitClosed(t, right.stopped, "right")
}

func TestAlign_Cancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	left := endless{stopped: make(chan struct{})}
	right := endless{stopped: make(chan struct{})}
	_, err := gloo.From(ctx, left, patterns.Align(byLetter, right)).Collect()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v, want the end of the context", err)
	}
}

func FuzzAlign(f *testing.F) {
	f.Add([]byte("abc"), []byte("acd"))
	f.Fuzz(func(t *testing.T, left, right []byte) {
		slices.Sort(left)
		slices.Sort(right)
		pairs, err := gloo.From(t.Context(), gloo.SliceSource(left),
			patterns.Align(cmp.Compare[byte], gloo.SliceSource(right))).Collect()
		if err != nil {
			t.Fatal(err)
		}
		var gotLeft, gotRight []byte
		for _, p := range pairs {
			if p.HasLeft {
				gotLeft = append(gotLeft, p.Left)
			}
			if p.HasRight {
				gotRight = append(gotRight, p.Right)
			}
			if p.HasLeft && p.HasRight && p.Left != p.Right {
				t.Errorf("the pair %v is not equal", p)
			}
		}
		if !slices.Equal(gotLeft, left) || !slices.Equal(gotRight, right) {
			t.Errorf("the pairs hold %q and %q, want %q and %q", gotLeft, gotRight, left, right)
		}
	})
}

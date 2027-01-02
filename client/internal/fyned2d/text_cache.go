package fyned2d

import (
	"container/list"
	"strings"

	"fyne.io/fyne/v2"
)

const replacementChar = "\uFFFD"

// TextLayoutKey uniquely identifies a cached single-line DirectWrite text layout.
type TextLayoutKey struct {
	Text          string
	FontFamily    string
	FontKey       string
	FontSize      float32
	Bold          bool
	Italic        bool
	Underline     bool
	Strikethrough bool
	TabWidth      int
}

// NormalizeSingleLineText matches Fyne's single-line canvas.Text semantics by
// stripping carriage returns and replacing newlines with the replacement glyph.
func NormalizeSingleLineText(s string) string {
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", replacementChar)
	return s
}

// ResolveSystemFontFamily maps a Fyne text style to a Windows default font family.
func ResolveSystemFontFamily(style fyne.TextStyle) string {
	switch {
	case style.Monospace:
		return "Consolas"
	case style.Symbol:
		return "Segoe UI Symbol"
	default:
		return "Segoe UI"
	}
}

// ComputeTextDrawOrigin computes the top-left drawing origin for measured single-line text
// inside boxSize, matching Fyne's GL painter horizontal and vertical alignment.
func ComputeTextDrawOrigin(pos fyne.Position, boxSize, measuredSize fyne.Size, align fyne.TextAlign) (float32, float32) {
	x := pos.X
	switch align {
	case fyne.TextAlignCenter:
		x += (boxSize.Width - measuredSize.Width) / 2
	case fyne.TextAlignTrailing:
		x += boxSize.Width - measuredSize.Width
	}
	y := pos.Y
	if boxSize.Height > measuredSize.Height {
		y += (boxSize.Height - measuredSize.Height) / 2
	}
	return x, y
}

type lruEntry[K comparable, V any] struct {
	key K
	val V
}

// LRUCache is a bounded least-recently-used cache. Callers must synchronize access.
type LRUCache[K comparable, V any] struct {
	maxEntries int
	onEvict    func(V)
	ll         *list.List
	entries    map[K]*list.Element
}

// NewLRUCache returns an LRUCache holding at most maxEntries items.
func NewLRUCache[K comparable, V any](maxEntries int, onEvict func(V)) *LRUCache[K, V] {
	if maxEntries <= 0 {
		maxEntries = 1
	}
	return &LRUCache[K, V]{
		maxEntries: maxEntries,
		onEvict:    onEvict,
		ll:         list.New(),
		entries:    make(map[K]*list.Element, maxEntries),
	}
}

// Get returns the value for key and promotes it to most-recently-used.
func (c *LRUCache[K, V]) Get(key K) (V, bool) {
	var zero V
	if c == nil {
		return zero, false
	}
	elem, ok := c.entries[key]
	if !ok {
		return zero, false
	}
	c.ll.MoveToFront(elem)
	return elem.Value.(*lruEntry[K, V]).val, true
}

// Put inserts or replaces key with val, invoking onEvict on any replaced or evicted value.
func (c *LRUCache[K, V]) Put(key K, val V) {
	if c == nil {
		if c.onEvict != nil {
			c.onEvict(val)
		}
		return
	}
	if elem, ok := c.entries[key]; ok {
		ent := elem.Value.(*lruEntry[K, V])
		old := ent.val
		ent.val = val
		c.ll.MoveToFront(elem)
		if c.onEvict != nil {
			c.onEvict(old)
		}
		return
	}

	elem := c.ll.PushFront(&lruEntry[K, V]{key: key, val: val})
	c.entries[key] = elem
	for c.ll.Len() > c.maxEntries {
		back := c.ll.Back()
		if back == nil {
			break
		}
		c.ll.Remove(back)
		ent := back.Value.(*lruEntry[K, V])
		delete(c.entries, ent.key)
		if c.onEvict != nil {
			c.onEvict(ent.val)
		}
	}
}

// Clear removes all items from the cache and invokes onEvict for each entry.
func (c *LRUCache[K, V]) Clear() {
	if c == nil {
		return
	}
	for elem := c.ll.Front(); elem != nil; elem = elem.Next() {
		if c.onEvict != nil {
			c.onEvict(elem.Value.(*lruEntry[K, V]).val)
		}
	}
	c.ll.Init()
	clear(c.entries)
}

// Len returns the number of entries currently stored in the cache.
func (c *LRUCache[K, V]) Len() int {
	if c == nil {
		return 0
	}
	return len(c.entries)
}

package friends

import (
	"slices"
	"sync"

	"github.com/ikafly144/au_mod_installer/v2/client/proximity"
	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

var _ proximity.BlockListProvider = (*CompositeBlockListProvider)(nil)

// CompositeBlockListProvider combines Discord SDK blocked user IDs with
// Mod of Us native block entries that carry a verified Discord user ID.
type CompositeBlockListProvider struct {
	mu            sync.Mutex
	discord       proximity.BlockListProvider
	discordCbID   int
	nativeBlocked []uint64
	listeners     map[int]func()
	nextID        int
	closed        bool
}

// NewCompositeBlockListProvider creates a BlockListProvider combining an optional
// Discord SDK provider and native Mod of Us blocks.
func NewCompositeBlockListProvider(discordProvider proximity.BlockListProvider) *CompositeBlockListProvider {
	p := &CompositeBlockListProvider{
		discord:   discordProvider,
		listeners: make(map[int]func()),
	}
	if discordProvider != nil {
		p.discordCbID = discordProvider.AddBlockListChangedCallback(func() {
			p.notify()
		})
	}
	return p
}

// SetNativeBlocks replaces the native blocked Discord user ID set and notifies
// listeners if the sorted deduplicated set changed.
func (p *CompositeBlockListProvider) SetNativeBlocks(blocks []commonrest.BlockedUserView) {
	if p == nil {
		return
	}
	next := make([]uint64, 0, len(blocks))
	for _, b := range blocks {
		if id := ParseDiscordUserID(b.DiscordUserID); id != 0 {
			next = append(next, id)
		}
	}
	slices.Sort(next)
	next = slices.Compact(next)

	p.mu.Lock()
	if p.closed || slices.Equal(p.nativeBlocked, next) {
		p.mu.Unlock()
		return
	}
	p.nativeBlocked = next
	listeners := p.snapshotListenersLocked()
	p.mu.Unlock()

	for _, cb := range listeners {
		cb()
	}
}

// BlockedUserIDs returns the sorted, deduplicated union of Discord and native blocked user IDs.
func (p *CompositeBlockListProvider) BlockedUserIDs() []uint64 {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	discord := p.discord
	native := slices.Clone(p.nativeBlocked)
	p.mu.Unlock()

	var discordIDs []uint64
	if discord != nil {
		discordIDs = discord.BlockedUserIDs()
	}
	if len(discordIDs) == 0 && len(native) == 0 {
		return nil
	}
	combined := make([]uint64, 0, len(discordIDs)+len(native))
	combined = append(combined, discordIDs...)
	combined = append(combined, native...)
	slices.Sort(combined)
	return slices.Compact(combined)
}

func (p *CompositeBlockListProvider) AddBlockListChangedCallback(cb func()) int {
	if p == nil || cb == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0
	}
	if p.listeners == nil {
		p.listeners = make(map[int]func())
	}
	p.nextID++
	id := p.nextID
	p.listeners[id] = cb
	return id
}

func (p *CompositeBlockListProvider) RemoveBlockListChangedCallback(id int) {
	if p == nil || id == 0 {
		return
	}
	p.mu.Lock()
	delete(p.listeners, id)
	p.mu.Unlock()
}

// Close detaches upstream Discord callbacks and clears listeners.
func (p *CompositeBlockListProvider) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	discord := p.discord
	cbID := p.discordCbID
	p.discordCbID = 0
	p.listeners = nil
	p.mu.Unlock()

	if discord != nil && cbID != 0 {
		discord.RemoveBlockListChangedCallback(cbID)
	}
}

func (p *CompositeBlockListProvider) notify() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	listeners := p.snapshotListenersLocked()
	p.mu.Unlock()

	for _, cb := range listeners {
		cb()
	}
}

func (p *CompositeBlockListProvider) snapshotListenersLocked() []func() {
	if len(p.listeners) == 0 {
		return nil
	}
	out := make([]func(), 0, len(p.listeners))
	for _, cb := range p.listeners {
		out = append(out, cb)
	}
	return out
}

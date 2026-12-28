package ui

import "sync"

// approvalBadges serializes both counting and posting so concurrent watchers
// cannot publish an older count after a newer one.
type approvalBadges struct {
	mu                           sync.Mutex
	acp, raw, plugin, credential int
	lastBadge                    int
	apply                        func(int)
}

func newApprovalBadges(apply func(int)) approvalBadges {
	return approvalBadges{lastBadge: -1, apply: apply}
}

func (b *approvalBadges) setACP(n int)        { b.set(&b.acp, n) }
func (b *approvalBadges) setRaw(n int)        { b.set(&b.raw, n) }
func (b *approvalBadges) setPlugin(n int)     { b.set(&b.plugin, n) }
func (b *approvalBadges) setCredential(n int) { b.set(&b.credential, n) }

func (b *approvalBadges) set(source *int, n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	*source = max(0, n)
	total := b.totalLocked()
	if total != b.lastBadge {
		b.lastBadge = total
		if b.apply != nil {
			b.apply(total)
		}
	}
}

func (b *approvalBadges) total() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.totalLocked()
}

func (b *approvalBadges) totalLocked() int {
	return b.acp + b.raw + b.plugin + b.credential
}

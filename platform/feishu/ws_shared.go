package feishu

import (
	"log/slog"
	"sync"

	"github.com/chenhg5/cc-connect/core"
)

// sharedWSGroup tracks all Platform instances sharing the same Feishu app
// WebSocket connection. When multiple projects use the same app_id, Feishu's
// server load-balances messages across WebSocket connections. By sharing a
// single connection and fanning out events to all platforms, every project
// receives every message and can apply its own allow_chat / allow_from filters.
type sharedWSGroup struct {
	mu        sync.RWMutex
	platforms []*Platform
	// dedup deduplicates messages across the whole group. OnP2MessageReceiveV1
	// fans every event out to all platforms sharing this app's WebSocket, so a
	// message that passes more than one platform's filters (notably p2p/direct
	// messages, which have no allow_chat to route them to a single project)
	// would otherwise be handled by every sibling — one duplicate reply each.
	dedup core.MessageDedup
}

var (
	sharedWSMu     sync.Mutex
	sharedWSGroups = map[string]*sharedWSGroup{} // key: app_id "|" domain
)

func sharedWSKey(appID, domain string) string {
	return appID + "|" + domain
}

// registerSharedWS registers a platform in the shared WebSocket group for its
// app_id+domain. Returns the group and whether this platform is the primary
// (first to register and responsible for owning the WebSocket connection).
func registerSharedWS(p *Platform) (group *sharedWSGroup, isPrimary bool) {
	key := sharedWSKey(p.appID, p.domain)
	sharedWSMu.Lock()
	defer sharedWSMu.Unlock()

	g, exists := sharedWSGroups[key]
	if !exists {
		g = &sharedWSGroup{}
		sharedWSGroups[key] = g
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.platforms = append(g.platforms, p)
	isPrimary = len(g.platforms) == 1
	if !isPrimary {
		slog.Info("feishu: sharing WebSocket connection",
			"app_id", p.appID, "platforms", len(g.platforms))
	}
	return g, isPrimary
}

// unregisterSharedWS removes a platform from its shared group.
// Returns the number of platforms remaining in the group.
func unregisterSharedWS(p *Platform) int {
	key := sharedWSKey(p.appID, p.domain)
	sharedWSMu.Lock()
	defer sharedWSMu.Unlock()

	g, exists := sharedWSGroups[key]
	if !exists {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for i, plat := range g.platforms {
		if plat == p {
			g.platforms = append(g.platforms[:i], g.platforms[i+1:]...)
			break
		}
	}
	remaining := len(g.platforms)
	if remaining == 0 {
		delete(sharedWSGroups, key)
	}
	return remaining
}

// claimMessage returns true if the caller is the first platform in the shared
// group to claim messageID for processing, and false if a sibling already
// claimed it. Callers MUST invoke this only after all per-platform filters
// (allow_from / allow_chat / @mention) pass, so that group routing for distinct
// chats is preserved: only platforms that would actually handle the message
// compete for the claim, and the first one wins. A nil group (platform not in
// any shared group) always permits processing.
func (g *sharedWSGroup) claimMessage(messageID string) bool {
	if g == nil {
		return true
	}
	return !g.dedup.IsDuplicate(messageID)
}

// allPlatforms returns a snapshot of all platforms in the group.
func (g *sharedWSGroup) allPlatforms() []*Platform {
	g.mu.RLock()
	defer g.mu.RUnlock()
	result := make([]*Platform, len(g.platforms))
	copy(result, g.platforms)
	return result
}

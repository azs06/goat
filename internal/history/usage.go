package history

import (
	"fmt"

	"github.com/azs06/goat/internal/provider"
)

// CacheUsage is the prompt cache usage of some responses.
type CacheUsage struct {
	Responses                   int
	PromptTokens, Read, Written int64
}

// HitPercent is the share of the prompt tokens that were read from cache.
func (u CacheUsage) HitPercent() int64 {
	if u.PromptTokens == 0 {
		return 0
	}
	return u.Read * 100 / u.PromptTokens
}

// HitText is the short cache hit rate the worked line and footer show, or "" when
// no response reported usage.
func (u CacheUsage) HitText() string {
	if u.Responses == 0 {
		return ""
	}
	return fmt.Sprintf("%d%% cached", u.HitPercent())
}

// ConversationCacheUsage sums the prompt cache usage of the active conversation's
// responses in entries.
func ConversationCacheUsage(entries []Entry) CacheUsage {
	return cacheUsageOf(ActiveEntries(entries))
}

// cacheUsageOf sums the prompt cache usage of the responses in entries.
func cacheUsageOf(entries []Entry) CacheUsage {
	var usage CacheUsage
	seen := map[string]bool{}
	for _, entry := range entries {
		// Every tool call of a response carries the same usage; count it once.
		if entry.PromptTokens == 0 || entry.ResponseID == "" || seen[entry.ResponseID] {
			continue
		}
		seen[entry.ResponseID] = true
		usage.Responses++
		usage.PromptTokens += entry.PromptTokens
		usage.Read += entry.CacheReadTokens
		usage.Written += entry.CacheWriteTokens
	}
	return usage
}

// TurnUsageText is what the responses recorded after before, the history as it was when
// the turn started, cost and how much of their input was read from cache. Either is ""
// when nothing priced, or nothing with usage, was recorded.
func TurnUsageText(before []Entry) (cost, cache string) {
	after, err := Load()
	if err != nil || len(after) <= len(before) {
		return "", ""
	}
	turn := after[len(before):]
	return turnCostText(turn), cacheUsageOf(turn).HitText()
}

// turnCostText is the cost of a turn's responses, or "" when nothing priced was used.
func turnCostText(turn []Entry) string {
	cost, responses, known := UsageCost(turn)
	if responses == 0 || (!known && cost == 0) {
		return ""
	}
	text := FormatCost(cost)
	if !known {
		text += "+"
	}
	return text
}

// WithUsage records a response's token usage on entry.
func WithUsage(entry Entry, usage provider.Usage, model string) Entry {
	entry.Model = model
	entry.ContextTokens = usage.ContextTokens()
	entry.PromptTokens = usage.InputTokens + usage.CacheReadTokens + usage.CacheWriteTokens
	entry.CacheReadTokens = usage.CacheReadTokens
	entry.CacheWriteTokens = usage.CacheWriteTokens
	return entry
}

package repomap

import (
	"context"
	"fmt"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

const (
	maxMemoryKeyBytes      = 256
	maxMemoryCategoryBytes = 64
	maxMemoryContentBytes  = 32 * 1024
	maxMemorySummaryTokens = MaxLexicalTokens // 4096
)

// MemoryService wraps domain.RepoMemoryStore with input validation and token-bounded
// Markdown summary rendering for repository persistent memory.
type MemoryService struct {
	store domain.RepoMemoryStore
}

// NewMemoryService constructs a MemoryService backed by store.
func NewMemoryService(store domain.RepoMemoryStore) *MemoryService {
	return &MemoryService{store: store}
}

// MemoryService returns a MemoryService backed by s.store when it implements domain.RepoMemoryStore.
func (s *Service) MemoryService() (*MemoryService, error) {
	if s == nil || s.store == nil {
		return nil, fmt.Errorf("%w: repomap service not configured", domain.ErrInvalidInput)
	}
	memStore, ok := s.store.(domain.RepoMemoryStore)
	if !ok {
		return nil, fmt.Errorf("%w: store does not implement domain.RepoMemoryStore", domain.ErrInvalidInput)
	}
	return NewMemoryService(memStore), nil
}

// GetMemory retrieves a single repository memory entry by (repoID, key).
func (m *MemoryService) GetMemory(ctx context.Context, repoID, key string) (*domain.RepoMemoryEntry, error) {
	if m == nil || m.store == nil {
		return nil, fmt.Errorf("%w: repo memory store not configured", domain.ErrInvalidInput)
	}
	repoID = strings.TrimSpace(repoID)
	key = strings.TrimSpace(key)
	if repoID == "" || key == "" {
		return nil, fmt.Errorf("%w: repo_id and key are required", domain.ErrInvalidInput)
	}
	if len(key) > maxMemoryKeyBytes || strings.ContainsRune(key, 0) {
		return nil, fmt.Errorf("%w: invalid memory key", domain.ErrInvalidInput)
	}
	return m.store.GetRepoMemoryEntry(ctx, repoID, key)
}

// ListMemory lists persistent memory entries for repoID, optionally filtered by category.
func (m *MemoryService) ListMemory(ctx context.Context, repoID, category string) ([]domain.RepoMemoryEntry, error) {
	if m == nil || m.store == nil {
		return nil, fmt.Errorf("%w: repo memory store not configured", domain.ErrInvalidInput)
	}
	repoID = strings.TrimSpace(repoID)
	if repoID == "" {
		return nil, fmt.Errorf("%w: repo_id is required", domain.ErrInvalidInput)
	}
	category = strings.TrimSpace(category)
	if len(category) > maxMemoryCategoryBytes || strings.ContainsRune(category, 0) {
		return nil, fmt.Errorf("%w: invalid memory category", domain.ErrInvalidInput)
	}
	entries, err := m.store.ListRepoMemoryEntries(ctx, repoID, category)
	if err != nil {
		return nil, err
	}
	if entries == nil {
		entries = []domain.RepoMemoryEntry{}
	}
	return entries, nil
}

// UpsertMemory validates and persists a repository memory entry keyed by (repo_id, key).
func (m *MemoryService) UpsertMemory(ctx context.Context, entry *domain.RepoMemoryEntry) error {
	if m == nil || m.store == nil {
		return fmt.Errorf("%w: repo memory store not configured", domain.ErrInvalidInput)
	}
	if entry == nil {
		return fmt.Errorf("%w: memory entry is required", domain.ErrInvalidInput)
	}
	entry.RepoID = strings.TrimSpace(entry.RepoID)
	entry.Key = strings.TrimSpace(entry.Key)
	entry.Category = strings.TrimSpace(entry.Category)
	if entry.RepoID == "" || entry.Key == "" {
		return fmt.Errorf("%w: repo_id and key are required", domain.ErrInvalidInput)
	}
	if len(entry.Key) > maxMemoryKeyBytes || strings.ContainsRune(entry.Key, 0) {
		return fmt.Errorf("%w: key exceeds %d bytes or contains NUL", domain.ErrInvalidInput, maxMemoryKeyBytes)
	}
	if entry.Category == "" {
		entry.Category = "general"
	}
	if len(entry.Category) > maxMemoryCategoryBytes || strings.ContainsRune(entry.Category, 0) {
		return fmt.Errorf("%w: category exceeds %d bytes or contains NUL", domain.ErrInvalidInput, maxMemoryCategoryBytes)
	}
	if strings.TrimSpace(entry.Content) == "" || len(entry.Content) > maxMemoryContentBytes || strings.ContainsRune(entry.Content, 0) {
		return fmt.Errorf("%w: content must be 1-%d bytes without NUL", domain.ErrInvalidInput, maxMemoryContentBytes)
	}
	if strings.TrimSpace(entry.MemoryID) == "" {
		entry.MemoryID = domain.MustNewID()
	}
	now := domain.NowUTC()
	if strings.TrimSpace(entry.CreatedAt) == "" {
		entry.CreatedAt = now
	}
	if strings.TrimSpace(entry.UpdatedAt) == "" {
		entry.UpdatedAt = now
	}
	return m.store.UpsertRepoMemoryEntry(ctx, entry)
}

// DeleteMemory removes a repository memory entry by (repoID, key).
func (m *MemoryService) DeleteMemory(ctx context.Context, repoID, key string) error {
	if m == nil || m.store == nil {
		return fmt.Errorf("%w: repo memory store not configured", domain.ErrInvalidInput)
	}
	repoID = strings.TrimSpace(repoID)
	key = strings.TrimSpace(key)
	if repoID == "" || key == "" {
		return fmt.Errorf("%w: repo_id and key are required", domain.ErrInvalidInput)
	}
	return m.store.DeleteRepoMemoryEntry(ctx, repoID, key)
}

// RenderMemorySummary formats a repository's memory entries into a Markdown summary strictly
// bounded within maxTokens (defaults to DefaultMemorySummaryTokens when <= 0, capped at 4096).
func (m *MemoryService) RenderMemorySummary(ctx context.Context, repoID string, maxTokens int) (string, error) {
	summary, _, _, err := m.RenderMemorySummaryDetailed(ctx, repoID, "", maxTokens)
	return summary, err
}

// RenderMemorySummaryDetailed renders a category-filtered Markdown summary of repository memory
// and returns the rendered text, estimated token count, and whether entries were truncated.
func (m *MemoryService) RenderMemorySummaryDetailed(ctx context.Context, repoID, category string, maxTokens int) (string, int, bool, error) {
	entries, err := m.ListMemory(ctx, repoID, category)
	if err != nil {
		return "", 0, false, err
	}
	budget := clampMemoryTokens(maxTokens)

	header := "# Repository Memory\n"
	if strings.TrimSpace(category) != "" {
		header = fmt.Sprintf("# Repository Memory (category: %s)\n", strings.TrimSpace(category))
	}
	if len(entries) == 0 {
		emptyDoc := header + "\n_No repository memory entries recorded._"
		out, est, trunc := TruncateToTokenBudget(emptyDoc, budget)
		return out, est, trunc, nil
	}

	var buf strings.Builder
	buf.WriteString(header)
	included := 0
	truncated := false

	for i, e := range entries {
		cat := e.Category
		if cat == "" {
			cat = "general"
		}
		var section strings.Builder
		fmt.Fprintf(&section, "\n## [%s] %s\n", cat, e.Key)
		if e.UpdatedAt != "" {
			fmt.Fprintf(&section, "_updated_at: %s_\n\n", e.UpdatedAt)
		} else {
			section.WriteString("\n")
		}
		section.WriteString(strings.TrimSpace(e.Content))
		section.WriteString("\n")

		candidate := buf.String() + section.String()
		if EstimateTokens(candidate) > budget {
			if included == 0 {
				trimmed, est, _ := TruncateToTokenBudget(candidate, budget)
				return trimmed, est, true, nil
			}
			omitted := len(entries) - i
			footer := fmt.Sprintf("\n... (%d more memory entries omitted to fit token budget)", omitted)
			if EstimateTokens(buf.String()+footer) <= budget {
				buf.WriteString(footer)
			}
			truncated = true
			break
		}
		buf.WriteString(section.String())
		included++
	}

	out := strings.TrimRight(buf.String(), "\n")
	est := EstimateTokens(out)
	if est > budget {
		out, est, _ = TruncateToTokenBudget(out, budget)
		truncated = true
	}
	return out, est, truncated, nil
}

func clampMemoryTokens(requested int) int {
	if requested <= 0 {
		return DefaultMemorySummaryTokens
	}
	if requested > maxMemorySummaryTokens {
		return maxMemorySummaryTokens
	}
	return requested
}

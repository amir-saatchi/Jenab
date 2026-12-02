package state

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/amir-saatchi/jenab/internal/app"
	"github.com/amir-saatchi/jenab/internal/id"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/store"
)

// PageListAPI lists a project's saved pages; *app.ConfigService has it.
type PageListAPI interface {
	List(ctx context.Context, p id.Project, kind store.ConfigKind) ([]app.ConfigItem, error)
}

// PageList is the Pages tab's list (SPEC 5.9): each project's saved pages
// with their titles and descriptions, read again as they change. Saved
// views aren't listed; they are building blocks.
type PageList struct {
	// ByProject is each project's pages as last read, by ID; a project not
	// read yet has none.
	ByProject map[id.Project][]app.ConfigItem
	// Err is why the project's pages can't be read.
	Err map[id.Project]string

	api  PageListAPI
	post Post
	read map[id.Project]int // counts the reads, so only the latest lands
	// failed is when the project's last read failed: Ensure tries again
	// after pageListRetry.
	failed map[id.Project]time.Time
}

// NewPageList makes the list; without api it lists nothing.
func NewPageList(api PageListAPI, post Post) *PageList {
	return &PageList{ByProject: map[id.Project][]app.ConfigItem{}, Err: map[id.Project]string{}, api: api, post: post, read: map[id.Project]int{}, failed: map[id.Project]time.Time{}}
}

// pageListRetry is how long a failed read of the pages waits before
// Ensure tries again, so a tab that stays open doesn't read in a loop.
var pageListRetry = 2 * time.Second

// Ensure reads the project's pages unless they were read, or are being
// read; a read that failed is tried again, pageListRetry after it.
func (l *PageList) Ensure(p id.Project) {
	if _, ok := l.read[p]; ok {
		if at, failed := l.failed[p]; !failed || time.Since(at) < pageListRetry {
			return
		}
	}
	l.Load(p)
}

// Load reads the project's pages.
func (l *PageList) Load(p id.Project) {
	if l.api == nil {
		l.read[p] = 0
		return
	}
	l.read[p]++
	n := l.read[p]
	delete(l.failed, p)
	go func() {
		items, err := l.api.List(background, p, store.KindPage)
		l.post(func() {
			if l.read[p] != n {
				return
			}
			if err != nil {
				l.Err[p] = errorText(err)
				l.failed[p] = time.Now()
				return
			}
			delete(l.Err, p)
			l.ByProject[p] = sortPages(items)
		})
	}()
}

// Changed reads the project's pages again after a page was saved or
// deleted, if they were read.
func (l *PageList) Changed(c project.ConfigsChanged) {
	if _, ok := l.read[c.Project]; !ok {
		return
	}
	for _, ch := range c.Changes {
		if ch.Kind == store.KindPage {
			l.Load(c.Project)
			return
		}
	}
}

// sortPages sorts pages by title, folded as the chat search folds it, so
// case, diacritics, ZWNJ and Arabic letter forms don't count (SPEC 5.9);
// the ID orders the same titles, and stands for an untitled page's.
func sortPages(items []app.ConfigItem) []app.ConfigItem {
	key := func(it app.ConfigItem) string {
		if it.Title == "" {
			return store.FoldText(it.ID)
		}
		return store.FoldText(it.Title)
	}
	slices.SortStableFunc(items, func(a, b app.ConfigItem) int {
		return cmp.Or(strings.Compare(key(a), key(b)), strings.Compare(a.ID, b.ID))
	})
	return items
}

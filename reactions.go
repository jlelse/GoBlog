package main

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"go.goblog.app/app/pkgs/contenttype"
)

const reactionsPostParam = "reactions"

var errReactionNotAllowed = errors.New("reaction not allowed")

type reactionOptions struct {
	allowed map[string]bool
	csv     string
}

// defaultReactionOptions is shared by every blog without a custom list and
// must not be mutated.
var defaultReactionOptions = parseReactionOptions("❤️,👍,🎉,😂,😱")

func parseReactionOptions(setting string) *reactionOptions {
	var values []string
	for value := range strings.SplitSeq(setting, ",") {
		if value = strings.TrimSpace(value); value != "" {
			values = append(values, value)
		}
	}
	if len(values) == 0 {
		return nil
	}
	allowed := make(map[string]bool, len(values))
	for _, value := range values {
		allowed[value] = true
	}
	return &reactionOptions{allowed: allowed, csv: strings.Join(values, ",")}
}

func (a *goBlog) reactionOptions(blog string) *reactionOptions {
	if bc := a.cfg.Blogs[blog]; bc != nil {
		if options := bc.allowedReactions.Load(); options != nil {
			return options
		}
	}
	return defaultReactionOptions
}

func (a *goBlog) reactionsEnabled(blog string) bool {
	bc, ok := a.cfg.Blogs[blog]
	return ok && bc.reactionsEnabled.Load()
}

func (a *goBlog) anyReactionsEnabled() bool {
	for _, bc := range a.cfg.Blogs {
		if bc.reactionsEnabled.Load() {
			return true
		}
	}
	return false
}

func (a *goBlog) reactionsEnabledForPost(p *post) bool {
	return p != nil && a.reactionsEnabled(p.Blog) && p.firstParameter(reactionsPostParam) != "false"
}

func (a *goBlog) reactionAllowed(blog, reaction string) bool {
	return a.reactionOptions(blog).allowed[reaction]
}

type reactionCounts string

func (r reactionCounts) cacheSize() int { return len(r) }

func (a *goBlog) reactionLookup() *pathLookup[reactionCounts] {
	a.reactionsInit.Do(func() {
		a.reactionsCache = newPathLookup(512, 6*time.Hour, &a.reactionsGeneration, a.queryReactionCounts)
	})
	return a.reactionsCache
}

func (a *goBlog) purgeReactionsCache() { a.reactionsGeneration.Add(1) }

func (a *goBlog) deleteReactionsCache(path string) { a.reactionLookup().invalidate(path) }

func (a *goBlog) saveAllowedReactions(blog, setting string) error {
	bc := a.cfg.Blogs[blog]
	if bc == nil {
		return errors.New("blog not found")
	}
	a.reactionsSettingsMu.Lock()
	defer a.reactionsSettingsMu.Unlock()
	if err := a.saveSettingValue(settingNameWithBlog(blog, reactionsSetting), setting); err != nil {
		return err
	}
	bc.allowedReactions.Store(parseReactionOptions(setting))
	a.purgeReactionsCache()
	return nil
}

func (a *goBlog) postReaction(w http.ResponseWriter, r *http.Request) {
	path := r.FormValue("path")         //nolint:gosec
	reaction := r.FormValue("reaction") //nolint:gosec
	if path == "" || reaction == "" {
		a.serveError(w, r, "", http.StatusBadRequest)
		return
	}
	counts, err := a.addReaction(r.Context(), path, reaction)
	a.writeReactions(w, r, counts, err)
}

func (a *goBlog) addReaction(ctx context.Context, path, reaction string) (reactionCounts, error) {
	if a.db == nil || a.db.writeDb == nil {
		return "", errors.New("database not initialized")
	}
	return a.reactionLookup().load(ctx, path, func() (reactionCounts, bool, error) {
		// Keep the writer until the counts are read so the response includes this
		// increment and doesn't have to acquire a second connection.
		conn, err := a.db.writeDb.Conn(ctx)
		if err != nil {
			return "", false, err
		}
		defer conn.Close()
		result, err := a.db.execOn(ctx, conn, `insert into reactions (path, reaction, count)
			select path, ?1, 1 from posts
			where path = ?2 and reactions_enabled(blog) and reaction_allowed(blog, ?1)
			and not exists (select 1 from post_parameters where path = ?2 and parameter = 'reactions' and value = 'false')
			on conflict (path, reaction) do update set count=count+1`, reaction, path)
		if err != nil {
			return "", false, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return "", true, err
		}
		if n == 0 {
			return "", false, errReactionNotAllowed
		}
		counts, err := a.db.readReactionCounts(ctx, conn, path)
		return counts, true, err
	})
}

func (a *goBlog) getReactions(w http.ResponseWriter, r *http.Request) {
	path := r.FormValue("path") //nolint:gosec
	if path == "" {
		a.serveError(w, r, "", http.StatusBadRequest)
		return
	}
	counts, err := a.reactionLookup().lookup(r.Context(), path)
	a.writeReactions(w, r, counts, err)
}

func (a *goBlog) writeReactions(w http.ResponseWriter, r *http.Request, counts reactionCounts, err error) {
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, errReactionNotAllowed) {
			status = http.StatusBadRequest
		}
		a.serveError(w, r, "", status)
		return
	}
	w.Header().Set(cacheControl, "no-store")
	w.Header().Set(contentType, contenttype.JSONUTF8)
	_, _ = io.WriteString(w, string(counts)) //nolint:gosec
}

func (a *goBlog) queryReactionCounts(ctx context.Context, path string) (reactionCounts, error) {
	if a.db == nil || a.db.readDb == nil {
		return "", errors.New("database not initialized")
	}
	return a.db.readReactionCounts(ctx, a.db.readDb, path)
}

func (db *database) readReactionCounts(ctx context.Context, conn sqlConnection, path string) (reactionCounts, error) {
	row := db.queryRowOn(ctx, conn, `select (
		select json_group_object(reaction, count) from reactions
		where path = p.path and count > 0 and reaction_allowed(p.blog, reaction)
		and not exists (select 1 from post_parameters where path = ?1 and parameter = 'reactions' and value = 'false')
	) from posts p where p.path = ?1`, path)
	var counts string
	err := row.Scan(&counts)
	return reactionCounts(counts), err
}

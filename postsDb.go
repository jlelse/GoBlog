package main

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/araddon/dateparse"
	"github.com/samber/lo"
	"go.goblog.app/app/pkgs/bufferpool"
	"go.goblog.app/app/pkgs/builderpool"
)

func (a *goBlog) checkPost(p *post, isNew, noUpdated bool) (err error) {
	if p == nil {
		return errors.New("no post")
	}
	now := time.Now().Local()
	nowString := now.Format(time.RFC3339)
	// Add parameters map
	if p.Parameters == nil {
		p.Parameters = map[string][]string{}
	}
	// Maybe add blog
	if p.Blog == "" {
		p.Blog = a.cfg.DefaultBlog
	}
	// Check blog
	if _, ok := a.cfg.Blogs[p.Blog]; !ok {
		return errors.New("blog doesn't exist")
	}
	// Maybe add section
	if p.Path == "" && p.Section == "" {
		// Has no path or section -> default section
		p.Section = a.getBlogFromPost(p).DefaultSection
	}
	// Check section
	if p.Section != "" {
		if _, ok := a.getBlogFromPost(p).Sections[p.Section]; !ok {
			return errors.New("section doesn't exist")
		}
	}
	// Fix and check date strings
	if p.Published != "" {
		p.Published, err = toLocal(p.Published)
		if err != nil {
			return err
		}
	}
	if p.Updated != "" {
		p.Updated, err = toLocal(p.Updated)
		if err != nil {
			return err
		}
	}
	// Maybe set published date
	if isNew && p.Published == "" && p.Section != "" {
		// Has no published date, but section -> published now
		p.Published = nowString
	}
	// Maybe set updated date
	if !isNew && !noUpdated {
		if p.Published != "" {
			if published, err := dateparse.ParseLocal(p.Published); err == nil && now.After(published) {
				// Has published date in the past, so add updated date
				p.Updated = nowString
			}
		} else if p.Updated != "" {
			if updated, err := dateparse.ParseLocal(p.Updated); err == nil && now.After(updated) {
				// Has updated date in the past, so add new updated date
				p.Updated = nowString
			}
		}
	}
	// Fix content
	p.Content = strings.TrimSuffix(strings.TrimPrefix(p.Content, "\n"), "\n")
	// Check status
	if p.Status == statusNil {
		p.Status = statusPublished
		if p.Published != "" {
			// If published time is in the future, set status to scheduled
			publishedTime, err := dateparse.ParseLocal(p.Published)
			if err != nil {
				return err
			}
			if publishedTime.After(now) {
				p.Status = statusScheduled
			}
		}
	} else if !validPostStatus(p.Status) {
		return errors.New("invalid post status")
	}
	// Check visibility
	if p.Visibility == visibilityNil {
		p.Visibility = visibilityPublic
	} else if !validPostVisibility(p.Visibility) {
		return errors.New("invalid post visibility")
	}
	// Cleanup params
	for pk, pvs := range p.Parameters {
		pvs = lo.Filter(pvs, func(s string, _ int) bool { return s != "" })
		if len(pvs) == 0 {
			delete(p.Parameters, pk)
			continue
		}
		p.Parameters[pk] = pvs
	}
	// Add context for replies and likes
	if isNew {
		a.addReplyTitleAndContext(p)
		a.addLikeTitleAndContext(p)
	}
	// Check path
	if p.Path != "/" {
		p.Path = strings.TrimSuffix(p.Path, "/")
	}
	if p.Path == "" {
		published, parseErr := dateparse.ParseLocal(p.Published)
		if parseErr != nil {
			published = now
		}
		if p.Slug == "" {
			p.Slug = fmt.Sprintf("%v-%02d-%02d-%v", published.Year(), int(published.Month()), published.Day(), randomString(5))
		}
		pathTmplString := cmp.Or(
			a.getBlogFromPost(p).Sections[p.Section].PathTemplate,
			"{{printf \""+a.getRelativePath(p.Blog, "/%v/%02d/%02d/%v")+"\" .Section .Year .Month .Slug}}",
		)
		pathTmpl, err := template.New("location").Parse(pathTmplString)
		if err != nil {
			return errors.New("failed to parse location template")
		}
		pathBuffer := bufferpool.Get()
		defer bufferpool.Put(pathBuffer)
		err = pathTmpl.Execute(pathBuffer, map[string]any{
			"BlogPath": a.getRelativePath(p.Blog, ""),
			"Year":     published.Year(),
			"Month":    int(published.Month()),
			"Day":      published.Day(),
			"Slug":     p.Slug,
			"Section":  p.Section,
		})
		if err != nil {
			return errors.New("failed to execute location template")
		}
		p.Path = pathBuffer.String()
	}
	if p.Path != "" && !strings.HasPrefix(p.Path, "/") {
		return errors.New("wrong path")
	}
	return nil
}

func (a *goBlog) createPost(p *post) error {
	return a.createOrReplacePost(p, &postCreationOptions{isNew: true})
}

func (a *goBlog) replacePost(p *post, oldPath string, oldStatus postStatus, oldVisibility postVisibility, noUpdated bool) error {
	return a.createOrReplacePost(p, &postCreationOptions{
		isNew:         false,
		oldPath:       oldPath,
		oldStatus:     oldStatus,
		oldVisibility: oldVisibility,
		noUpdated:     noUpdated,
	})
}

type postCreationOptions struct {
	isNew, noUpdated bool
	oldPath          string
	oldStatus        postStatus
	oldVisibility    postVisibility
}

func (a *goBlog) createOrReplacePost(p *post, o *postCreationOptions) error {
	// Check post
	if err := a.checkPost(p, o.isNew, o.noUpdated); err != nil {
		return err
	}
	// Save to db
	if err := a.db.savePost(p, o); err != nil {
		return err
	}
	// Reload post from database
	p, err := a.getPost(p.Path)
	if err != nil {
		// Failed to reload post from database
		return err
	}
	// Trigger hooks
	if p.Status == statusPublished && (p.Visibility == visibilityPublic || p.Visibility == visibilityUnlisted) {
		if o.isNew || o.oldStatus == statusScheduled || (o.oldStatus != statusPublished && o.oldVisibility != visibilityPublic && o.oldVisibility != visibilityUnlisted) {
			defer a.postPostHooks(p)
		} else {
			defer a.postUpdateHooks(p)
		}
	}
	// Purge cache
	a.purgeCache()
	return nil
}

// Save check post to database
func (db *database) savePost(p *post, o *postCreationOptions) error {
	// Check
	if !o.isNew && o.oldPath == "" {
		return errors.New("old path required")
	}
	// Compute word and char counts before acquiring the lock
	contentText := db.a.renderTextSafe(p.Content)
	wc := wordCount(contentText)
	cc := charCount(contentText)
	// Lock post creation
	db.pcm.Lock()
	defer db.pcm.Unlock()
	// Build SQL
	sqlBuilder := builderpool.Get()
	defer builderpool.Put(sqlBuilder)
	var sqlArgs []any
	// Begin transaction
	sqlBuilder.WriteString("begin;")
	if o.isNew {
		// Insert post
		sqlBuilder.WriteString("insert into posts (path, content, published, updated, blog, section, status, visibility, priority, wordcount, charcount) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);")
		sqlArgs = append(sqlArgs, p.Path, p.Content, toUTCSafe(p.Published), toUTCSafe(p.Updated), p.Blog, p.Section, p.Status, p.Visibility, p.Priority, wc, cc)
		// Insert all parameters
		for param, values := range p.Parameters {
			for _, value := range lo.Filter(values, loStringNotEmpty) {
				sqlBuilder.WriteString("insert into post_parameters (path, parameter, value) values (?, ?, ?);")
				sqlArgs = append(sqlArgs, p.Path, param, value)
			}
		}
	} else {
		// Read old parameters before building the query (we hold the lock, so data won't change)
		oldParamRows, err := db.readPostParamRows(o.oldPath)
		if err != nil {
			return err
		}
		// Update post (path update cascades to post_parameters via foreign key)
		sqlBuilder.WriteString("update posts set path = ?, content = ?, published = ?, updated = ?, blog = ?, section = ?, status = ?, visibility = ?, priority = ?, wordcount = ?, charcount = ? where path = ?;")
		sqlArgs = append(sqlArgs, p.Path, p.Content, toUTCSafe(p.Published), toUTCSafe(p.Updated), p.Blog, p.Section, p.Status, p.Visibility, p.Priority, wc, cc, o.oldPath)
		// Build new parameters map (filtered)
		newParams := map[string][]string{}
		for param, values := range p.Parameters {
			filtered := lo.Filter(values, loStringNotEmpty)
			if len(filtered) > 0 {
				newParams[param] = filtered
			}
		}
		// Diff parameters: update/delete/insert using shared helper
		for name, oldRows := range oldParamRows {
			diffParamSQL(sqlBuilder, &sqlArgs, p.Path, name, oldRows, newParams[name])
		}
		for name, newValues := range newParams {
			if _, exists := oldParamRows[name]; !exists {
				diffParamSQL(sqlBuilder, &sqlArgs, p.Path, name, nil, newValues)
			}
		}
	}
	// Commit transaction
	sqlBuilder.WriteString("commit;")
	// Execute
	if _, err := db.Exec(sqlBuilder.String(), sqlArgs...); err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed: posts.path") {
			return errors.New("post already exists at given path")
		}
		return err
	}
	db.routeGeneration.Add(1)
	db.a.deleteReactionsCache(p.Path)
	if o.oldPath != "" && o.oldPath != p.Path {
		db.a.deleteReactionsCache(o.oldPath)
	}
	// Update FTS index
	db.rebuildFTSIndex()
	return nil
}

// paramRow is a post_parameters row with its database id.
type paramRow struct {
	id    int
	value string
}

// readPostParamRows reads all parameters for a post path with their IDs, grouped by parameter name.
func (db *database) readPostParamRows(path string) (map[string][]paramRow, error) {
	rows, err := db.Query("select id, parameter, value from post_parameters where path = ? order by id", path)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	params := map[string][]paramRow{}
	for rows.Next() {
		var id int
		var name, value string
		if err := rows.Scan(&id, &name, &value); err != nil {
			return nil, err
		}
		params[name] = append(params[name], paramRow{id: id, value: value})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return params, nil
}

// diffParamSQL appends UPDATE/DELETE/INSERT statements for a single parameter to the builder.
// Existing rows are updated in place; excess old rows are deleted; new values beyond old rows are inserted.
func diffParamSQL(sqlBuilder *strings.Builder, sqlArgs *[]any, path, param string, oldRows []paramRow, newValues []string) {
	minLen := min(len(oldRows), len(newValues))
	for i := range minLen {
		if oldRows[i].value != newValues[i] {
			sqlBuilder.WriteString("update post_parameters set value = ? where id = ?;")
			*sqlArgs = append(*sqlArgs, newValues[i], oldRows[i].id)
		}
	}
	for i := minLen; i < len(oldRows); i++ {
		sqlBuilder.WriteString("delete from post_parameters where id = ?;")
		*sqlArgs = append(*sqlArgs, oldRows[i].id)
	}
	for i := minLen; i < len(newValues); i++ {
		sqlBuilder.WriteString("insert into post_parameters (path, parameter, value) values (?, ?, ?);")
		*sqlArgs = append(*sqlArgs, path, param, newValues[i])
	}
}

func (a *goBlog) deletePost(path string) error {
	if path == "" {
		return errors.New("path required")
	}
	// Lock post creation
	a.db.pcm.Lock()
	defer a.db.pcm.Unlock()
	// Check if post exists
	p, err := a.getPost(path)
	if err != nil {
		return err
	}
	// Post exists, check if it's already marked as deleted
	if p.Deleted() {
		// Post is already marked as deleted, delete it from database
		if _, err = a.db.Exec(
			`begin;	delete from posts where path = ?; insert or ignore into deleted (path) values (?); commit;`,
			p.Path, p.Path, p.Path,
		); err != nil {
			return err
		}
		a.db.routeGeneration.Add(1)
		// Rebuild FTS index
		a.db.rebuildFTSIndex()
		// Purge cache
		a.purgeCache()
		a.deleteReactionsCache(p.Path)
	} else {
		// Update post status
		p.Status = p.Status + statusDeletedSuffix
		// Add parameter
		deletedTime := utcNowString()
		if p.Parameters == nil {
			p.Parameters = map[string][]string{}
		}
		p.Parameters["deleted"] = []string{deletedTime}
		// Mark post as deleted
		if _, err = a.db.Exec(
			`begin;	update posts set status = ? where path = ?; delete from post_parameters where path = ? and parameter = 'deleted'; insert into post_parameters (path, parameter, value) values (?, 'deleted', ?); commit;`,
			p.Status, p.Path, p.Path, p.Path, deletedTime,
		); err != nil {
			return err
		}
		a.db.routeGeneration.Add(1)
		// Rebuild FTS index
		a.db.rebuildFTSIndex()
		// Purge cache
		a.purgeCache()
		// Trigger hooks
		a.postDeleteHooks(p)
	}
	return nil
}

func (a *goBlog) undeletePost(path string) error {
	if path == "" {
		return errors.New("path required")
	}
	// Lock post creation
	a.db.pcm.Lock()
	defer a.db.pcm.Unlock()
	// Check if post exists
	p, err := a.getPost(path)
	if err != nil {
		return err
	}
	// Post exists, update status and parameters
	p.Status = postStatus(strings.TrimSuffix(string(p.Status), string(statusDeletedSuffix)))
	// Remove parameter
	p.Parameters["deleted"] = nil
	// Update database
	if _, err = a.db.Exec(
		`begin;	update posts set status = ? where path = ?; delete from post_parameters where path = ? and parameter = 'deleted'; commit;`,
		p.Status, p.Path, p.Path,
	); err != nil {
		return err
	}
	a.db.routeGeneration.Add(1)
	// Rebuild FTS index
	a.db.rebuildFTSIndex()
	// Purge cache
	a.purgeCache()
	// Trigger hooks
	a.postUndeleteHooks(p)
	return nil
}

func (db *database) replacePostParam(path, param string, values []string) error {
	return db.replacePostParams(path, map[string][]string{param: values})
}

func (db *database) replacePostParams(path string, params map[string][]string) error {
	// Lock post creation
	db.pcm.Lock()
	defer db.pcm.Unlock()
	// Read existing rows
	allRows, err := db.readPostParamRows(path)
	if err != nil {
		return err
	}
	// Build SQL
	sqlBuilder := builderpool.Get()
	defer builderpool.Put(sqlBuilder)
	var sqlArgs []any
	for param, values := range params {
		diffParamSQL(sqlBuilder, &sqlArgs, path, param, allRows[param], lo.Filter(values, loStringNotEmpty))
	}
	if sqlBuilder.Len() == 0 {
		return nil
	}
	if err := db.execTransaction(context.Background(), sqlBuilder.String(), sqlArgs...); err != nil {
		return err
	}
	if _, changed := params[reactionsPostParam]; changed {
		db.a.deleteReactionsCache(path)
	}
	if _, changed := params["aliases"]; changed {
		db.routeGeneration.Add(1)
	}
	// Update FTS index
	db.rebuildFTSIndex()
	return nil
}

type postsRequestConfig struct {
	search                                      string
	blogs                                       []string
	path                                        string
	limit                                       int
	offset                                      int
	sections                                    []string
	status                                      []postStatus
	visibility                                  []postVisibility
	taxonomy                                    *configTaxonomy
	taxonomyValue                               string
	anyParams                                   []string   // filter for posts that have any of these parameters (with non-empty values)
	allParams                                   []string   // filter for posts that have all these parameters (with non-empty values)
	allParamValues                              [][]string // ... with exactly these values
	parameter                                   string     // filter for posts that have this parameter (with non-empty value)
	parameterValue                              string     // ... with exactly this value
	excludeParameter                            string     // exclude posts that have this parameter (with non-empty value)
	excludeParameterValue                       string     // ... with exactly this value
	publishedYear, publishedMonth, publishedDay int
	publishedBefore                             time.Time
	randomOrder                                 bool
	priorityOrder                               bool
	ascendingOrder                              bool
	fetchWithoutParams                          bool     // fetch posts without parameters
	fetchParams                                 []string // only fetch these parameters
	withoutRenderedTitle                        bool     // fetch posts without rendered title
	usesFile                                    string
}

func buildPostsQuery(c *postsRequestConfig, selection string) (query string, args []any, err error) {
	return buildPostsQueryWithOrder(c, selection, true)
}

// addPublishedRangeFilter adds an index-friendly range filter for local calendar dates.
// Posts are stored as canonical UTC RFC 3339 strings, so UTC boundaries computed from
// time.Local match the previous tolocal() comparison and follow TZ changes at query time.
func addPublishedRangeFilter(queryBuilder *strings.Builder, args *[]any, year, month, day int) {
	if year < 1 || year > 9999 {
		queryBuilder.WriteString(" and 0")
		return
	}
	startYear, startMonth, startDay := year, cmp.Or(month, 1), cmp.Or(day, 1)
	// Validate the requested UTC calendar date instead of letting time.Date normalize
	// invalid input like 2021-13 or 2021-05-32 into a different valid period.
	startDate := time.Date(startYear, time.Month(startMonth), startDay, 0, 0, 0, 0, time.UTC)
	if startDate.Year() != startYear || int(startDate.Month()) != startMonth || startDate.Day() != startDay {
		queryBuilder.WriteString(" and 0")
		return
	}
	var endDate time.Time
	switch {
	case day != 0:
		endDate = startDate.AddDate(0, 0, 1)
	case month != 0:
		endDate = startDate.AddDate(0, 1, 0)
	default:
		endDate = startDate.AddDate(1, 0, 0)
	}
	start := localDateStart(startYear, startMonth, startDay)
	end := localDateStart(endDate.Year(), int(endDate.Month()), endDate.Day())
	if !end.After(start) {
		queryBuilder.WriteString(" and 0")
		return
	}
	queryBuilder.WriteString(" and published >= @publishedstart and published < @publishedend")
	*args = append(*args,
		sql.Named("publishedstart", formatUTCUpperBound(start, false)),
		sql.Named("publishedend", formatUTCUpperBound(end, true)),
	)
}

// localDateStart returns the first instant whose local calendar date is at least
// the requested date. Midnight may not exist (DST gap) or may occur twice
// (DST fall-back); in both cases time.Date alone is not enough.
func localDateStart(year, month, day int) time.Time {
	start := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.Local)
	y, m, d := start.Date()
	targetDate := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	actualDate := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	if actualDate.Before(targetDate) {
		// A forward transition skipped local midnight; the transition instant is
		// the first instant with a local date at or after the requested date.
		if _, end := start.ZoneBounds(); !end.IsZero() {
			return end
		}
		return start
	}
	if actualDate.Equal(targetDate) {
		// If the previous second is still on the requested local date, midnight
		// occurs twice. Find the earlier occurrence using the previous zone offset.
		if prev := start.Add(-time.Second); sameLocalDate(prev, year, month, day) {
			if periodStart, _ := start.ZoneBounds(); !periodStart.IsZero() && !periodStart.After(start) {
				_, prevOffset := periodStart.Add(-time.Second).Zone()
				earlier := targetDate.Add(-time.Duration(prevOffset) * time.Second).In(time.Local)
				if earlier.Before(start) && sameLocalDate(earlier, year, month, day) {
					return earlier
				}
			}
		}
	}
	return start
}

func sameLocalDate(t time.Time, year, month, day int) bool {
	y, m, d := t.In(time.Local).Date()
	return y == year && int(m) == month && d == day
}

// formatUTCUpperBound formats canonical UTC timestamps. For the exclusive end
// boundary, year 10000 is clamped after the last representable year-9999 timestamp.
func formatUTCUpperBound(t time.Time, upper bool) string {
	utc := t.UTC()
	if upper && utc.Year() > 9999 {
		return "9999-12-31T23:59:59Z~"
	}
	return utc.Format(time.RFC3339)
}

func buildPostsQueryWithOrder(c *postsRequestConfig, selection string, ordered bool) (query string, args []any, err error) {
	queryBuilder := builderpool.Get()
	defer builderpool.Put(queryBuilder)
	// Selection
	queryBuilder.WriteString("select ")
	queryBuilder.WriteString(selection)
	queryBuilder.WriteString(" from posts")
	// Filter
	queryBuilder.WriteString(" where 1")
	if c.search != "" {
		queryBuilder.WriteString(" and path in (select ps.path from posts_fts(@search) ps)")
		args = append(args, sql.Named("search", c.search))
	}
	if c.path != "" {
		queryBuilder.WriteString(" and path = @path")
		args = append(args, sql.Named("path", c.path))
	}
	if len(c.status) > 0 {
		queryBuilder.WriteString(" and status in (")
		for i, status := range c.status {
			if i > 0 {
				queryBuilder.WriteString(", ")
			}
			named := "status" + strconv.Itoa(i)
			queryBuilder.WriteString("@")
			queryBuilder.WriteString(named)
			args = append(args, sql.Named(named, status))
		}
		queryBuilder.WriteString(")")
	}
	if len(c.visibility) > 0 {
		queryBuilder.WriteString(" and visibility in (")
		for i, visibility := range c.visibility {
			if i > 0 {
				queryBuilder.WriteString(", ")
			}
			named := "visibility" + strconv.Itoa(i)
			queryBuilder.WriteString("@")
			queryBuilder.WriteString(named)
			args = append(args, sql.Named(named, visibility))
		}
		queryBuilder.WriteString(")")
	}
	if len(c.blogs) > 0 {
		queryBuilder.WriteString(" and blog in (")
		for i, blog := range c.blogs {
			if i > 0 {
				queryBuilder.WriteString(", ")
			}
			named := "blog" + strconv.Itoa(i)
			queryBuilder.WriteString("@")
			queryBuilder.WriteString(named)
			args = append(args, sql.Named(named, blog))
		}
		queryBuilder.WriteString(")")
	}
	if len(c.allParams) > 0 || len(c.allParamValues) > 0 || c.parameter != "" {
		allParams := c.allParams
		allParamValues := c.allParamValues
		if c.parameter != "" {
			allParams = append(slices.Clone(allParams), c.parameter)
			allParamValues = append(slices.Clone(allParamValues), []string{c.parameterValue})
		}
		if len(allParamValues) != len(allParams) {
			return "", nil, errors.New("number of parameters != number of parameter values")
		}
		for i, param := range allParams {
			if param == "" {
				continue
			}
			named := "allparam" + strconv.Itoa(i)
			queryBuilder.WriteString(" and path in (select path from post_parameters where parameter = @")
			queryBuilder.WriteString(named)
			queryBuilder.WriteString(" and ")
			paramValues := lo.Filter(allParamValues[i], func(i string, _ int) bool { return i != "" })
			if len(paramValues) > 0 {
				queryBuilder.WriteString("value in (")
				for ii, paramValue := range paramValues {
					if ii > 0 {
						queryBuilder.WriteString(", ")
					}
					queryBuilder.WriteString("@")
					namedVal := "allparamval" + strconv.Itoa(i) + "x" + strconv.Itoa(ii)
					queryBuilder.WriteString(namedVal)
					args = append(args, sql.Named(namedVal, paramValue))
				}
				queryBuilder.WriteString(")")
			} else {
				queryBuilder.WriteString("length(coalesce(value, '')) > 0")
			}
			queryBuilder.WriteString(")")
			args = append(args, sql.Named(named, param))
		}
	}
	if len(c.anyParams) > 0 {
		queryBuilder.WriteString(" and path in (select path from post_parameters where parameter in (")
		for i, param := range c.anyParams {
			if i > 0 {
				queryBuilder.WriteString(", ")
			}
			named := "anyparam" + strconv.Itoa(i)
			queryBuilder.WriteString("@")
			queryBuilder.WriteString(named)
			args = append(args, sql.Named(named, param))
		}
		queryBuilder.WriteString(") and length(coalesce(value, '')) > 0)")
	}
	if c.excludeParameter != "" {
		if c.excludeParameterValue != "" {
			queryBuilder.WriteString(" and path not in (select path from post_parameters where parameter = @param and value = @paramval)")
			args = append(args, sql.Named("param", c.excludeParameter), sql.Named("paramval", c.excludeParameterValue))
		} else {
			queryBuilder.WriteString(" and path not in (select path from post_parameters where parameter = @param and length(coalesce(value, '')) > 0)")
			args = append(args, sql.Named("param", c.excludeParameter))
		}
	}
	if c.taxonomy != nil && len(c.taxonomyValue) > 0 {
		queryBuilder.WriteString(" and path in (select path from post_parameters where parameter = @taxname and lowerx(value) = lowerx(@taxval))")
		args = append(args, sql.Named("taxname", c.taxonomy.Name), sql.Named("taxval", c.taxonomyValue))
	}
	if len(c.sections) > 0 {
		queryBuilder.WriteString(" and section in (")
		for i, section := range c.sections {
			if i > 0 {
				queryBuilder.WriteString(", ")
			}
			named := "section" + strconv.Itoa(i)
			queryBuilder.WriteString("@")
			queryBuilder.WriteString(named)
			args = append(args, sql.Named(named, section))
		}
		queryBuilder.WriteString(")")
	}
	switch {
	case c.publishedYear != 0 && c.publishedMonth != 0 && c.publishedDay != 0:
		addPublishedRangeFilter(queryBuilder, &args, c.publishedYear, c.publishedMonth, c.publishedDay)
	case c.publishedYear != 0 && c.publishedMonth != 0:
		addPublishedRangeFilter(queryBuilder, &args, c.publishedYear, c.publishedMonth, 0)
	case c.publishedYear != 0:
		addPublishedRangeFilter(queryBuilder, &args, c.publishedYear, 0, 0)
		if c.publishedDay != 0 {
			// Day without month cannot be a single range; keep the tolocal fallback.
			queryBuilder.WriteString(" and substr(tolocal(published), 9, 2) = @publishedday")
			args = append(args, sql.Named("publishedday", fmt.Sprintf("%02d", c.publishedDay)))
		}
	default:
		// Month/day without year cannot be expressed as a single range.
		if c.publishedMonth != 0 {
			queryBuilder.WriteString(" and substr(tolocal(published), 6, 2) = @publishedmonth")
			args = append(args, sql.Named("publishedmonth", fmt.Sprintf("%02d", c.publishedMonth)))
		}
		if c.publishedDay != 0 {
			queryBuilder.WriteString(" and substr(tolocal(published), 9, 2) = @publishedday")
			args = append(args, sql.Named("publishedday", fmt.Sprintf("%02d", c.publishedDay)))
		}
	}
	if !c.publishedBefore.IsZero() {
		queryBuilder.WriteString(" and published != '' and published < @publishedbefore")
		args = append(args, sql.Named("publishedbefore", c.publishedBefore.UTC().Format(time.RFC3339)))
	}
	if c.usesFile != "" {
		queryBuilder.WriteString(" and path in (select ps.path from posts_fts ps where ps.content MATCH '\"' || @usesfile || '\"' union all select pp.path from post_parameters pp where pp.value LIKE '%' || @usesfile || '%' )")
		args = append(args, sql.Named("usesfile", c.usesFile))
	}
	// Order
	if ordered {
		queryBuilder.WriteString(" order by ")
		if c.randomOrder {
			queryBuilder.WriteString("random()")
		} else {
			if c.priorityOrder {
				queryBuilder.WriteString("priority desc, ")
			}
			queryBuilder.WriteString("published")
			if c.ascendingOrder {
				queryBuilder.WriteString(" asc")
			} else {
				queryBuilder.WriteString(" desc")
			}
		}
	}
	// Limit & Offset
	if c.limit != 0 || c.offset != 0 {
		queryBuilder.WriteString(" limit @limit offset @offset")
		args = append(args, sql.Named("limit", c.limit), sql.Named("offset", c.offset))
	}
	return queryBuilder.String(), args, nil
}

func (db *database) loadPostParameters(ctx context.Context, posts []*post, parameters ...string) (err error) {
	if len(posts) == 0 {
		return nil
	}
	// Build query
	sqlArgs := make([]any, 0, len(posts)+len(parameters))
	queryBuilder := builderpool.Get()
	defer builderpool.Put(queryBuilder)
	queryBuilder.WriteString("select path, parameter, value from post_parameters where")
	// Paths
	queryBuilder.WriteString(" path in (")
	for i, p := range posts {
		if i > 0 {
			queryBuilder.WriteString(", ")
		}
		named := "path" + strconv.Itoa(i)
		queryBuilder.WriteString("@")
		queryBuilder.WriteString(named)
		sqlArgs = append(sqlArgs, sql.Named(named, p.Path))
	}
	queryBuilder.WriteString(")")
	// Parameters
	if len(parameters) > 0 {
		queryBuilder.WriteString(" and parameter in (")
		for i, p := range parameters {
			if i > 0 {
				queryBuilder.WriteString(", ")
			}
			named := "param" + strconv.Itoa(i)
			queryBuilder.WriteString("@")
			queryBuilder.WriteString(named)
			sqlArgs = append(sqlArgs, sql.Named(named, p))
		}
		queryBuilder.WriteString(")")
	}
	// Order
	queryBuilder.WriteString(" order by id")
	// Query
	rows, err := db.QueryContext(ctx, queryBuilder.String(), sqlArgs...)
	if err != nil {
		return err
	}
	defer rows.Close()
	// Result
	var path, name, value string
	params := make(map[string]map[string][]string, len(posts))
	for rows.Next() {
		if err = rows.Scan(&path, &name, &value); err != nil {
			return err
		}
		m, ok := params[path]
		if !ok {
			m = map[string][]string{}
		}
		m[name] = append(m[name], value)
		params[path] = m
	}
	if err = rows.Err(); err != nil {
		return err
	}
	// Add to posts
	for _, p := range posts {
		p.Parameters = params[p.Path]
	}
	return nil
}

func withSearchFallback[T any](config *postsRequestConfig, query func(*postsRequestConfig) (T, error)) (T, error) {
	result, err := query(config)
	if err == nil || config.search == "" {
		return result, err
	}
	// FTS5 parses even bound parameters as expressions. Retry rejected syntax as literal terms.
	msg := err.Error()
	if !strings.HasPrefix(msg, "no such column: ") && !strings.HasPrefix(msg, "fts5: syntax error") &&
		msg != "unterminated string" && !strings.HasPrefix(msg, "expected integer, got ") {
		return result, err
	}
	terms := strings.Fields(strings.ReplaceAll(config.search, "\x00", " "))
	for i, term := range terms {
		terms[i] = strings.ReplaceAll(term, `"`, `""`)
	}
	literal := *config
	literal.search = `"` + strings.Join(terms, `" "`) + `"`
	return query(&literal)
}

func (a *goBlog) getPosts(config *postsRequestConfig) ([]*post, error) {
	return a.getPostsContext(context.Background(), config)
}

func (a *goBlog) getPostsContext(ctx context.Context, config *postsRequestConfig) ([]*post, error) {
	return withSearchFallback(config, func(c *postsRequestConfig) ([]*post, error) {
		return a.queryPosts(ctx, c)
	})
}

func (a *goBlog) queryPosts(ctx context.Context, config *postsRequestConfig) (posts []*post, err error) {
	// Query posts
	query, queryParams, err := buildPostsQuery(config, "path, coalesce(content, ''), coalesce(published, ''), coalesce(updated, ''), blog, coalesce(section, ''), status, visibility, priority")
	if err != nil {
		return nil, err
	}
	rows, err := a.db.QueryContext(ctx, query, queryParams...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if config.limit > 0 {
		posts = make([]*post, 0, min(config.limit, 1000))
	}
	// Prepare row scanning
	var path, content, published, updated, blog, section, status, visibility string
	var priority int
	for rows.Next() {
		if err = rows.Scan(&path, &content, &published, &updated, &blog, &section, &status, &visibility, &priority); err != nil {
			return nil, err
		}
		// Create new post, fill and add to list
		p := &post{
			Path:       path,
			Content:    content,
			Published:  toLocalSafe(published),
			Updated:    toLocalSafe(updated),
			Blog:       blog,
			Section:    section,
			Status:     postStatus(status),
			Visibility: postVisibility(visibility),
			Priority:   priority,
		}
		posts = append(posts, p)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if !config.fetchWithoutParams {
		err = a.db.loadPostParameters(ctx, posts, config.fetchParams...)
		if err != nil {
			return nil, err
		}
	}
	// Render post title
	if !config.withoutRenderedTitle {
		for _, p := range posts {
			if t := p.Title(); t != "" {
				p.RenderedTitle = a.renderMdTitle(t)
			}
		}
	}
	return posts, nil
}

func (a *goBlog) getPost(path string) (*post, error) {
	return a.getPostContext(context.Background(), path)
}

func (a *goBlog) getPostContext(ctx context.Context, path string) (*post, error) {
	posts, err := a.getPostsContext(ctx, &postsRequestConfig{path: path, limit: 1})
	if err != nil {
		return nil, err
	} else if len(posts) == 0 {
		return nil, errPostNotFound
	}
	return posts[0], nil
}

func (db *database) countPosts(config *postsRequestConfig) (int, error) {
	return withSearchFallback(config, db.queryPostCount)
}

func (db *database) queryPostCount(config *postsRequestConfig) (count int, err error) {
	// Each row is a unique post. Ordering cannot affect the count, even with a limit and offset.
	query, params, err := buildPostsQueryWithOrder(config, "1", false)
	if err != nil {
		return
	}
	row, err := db.QueryRow("select count(*) from ("+query+")", params...)
	if err != nil {
		return
	}
	err = row.Scan(&count)
	return
}

func (a *goBlog) getRandomPostPath(blog string) (path string, err error) {
	sections := lo.Keys(a.cfg.Blogs[blog].Sections)
	query, params, err := buildPostsQuery(&postsRequestConfig{
		randomOrder: true,
		limit:       1,
		blogs:       []string{blog},
		sections:    sections,
		visibility:  []postVisibility{visibilityPublic},
		status:      []postStatus{statusPublished},
	}, "path")
	if err != nil {
		return
	}
	row, err := a.db.QueryRow(query, params...)
	if err != nil {
		return
	}
	err = row.Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errPostNotFound
	} else if err != nil {
		return "", err
	}
	return path, nil
}

func (db *database) queryPublicTaxonomy(blog, taxonomy, query string) (*sql.Rows, error) {
	return db.Query(`with taxonomy_posts as (
		select path, value from post_parameters where parameter = @tax and value != ''
		and path in (select path from posts where blog = @blog and status = @status and visibility = @visibility)
	) `+query,
		sql.Named("tax", taxonomy), sql.Named("blog", blog), sql.Named("status", statusPublished), sql.Named("visibility", visibilityPublic),
	)
}

type taxonomyCount struct {
	value string
	count int
}

func (db *database) taxonomyCounts(blog, taxonomy string) ([]taxonomyCount, error) {
	rows, err := db.queryPublicTaxonomy(blog, taxonomy, `select min(value), count(distinct path) as uses
		from taxonomy_posts group by lowerx(value) order by uses desc, lowerx(value)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values []taxonomyCount
	for rows.Next() {
		var tag taxonomyCount
		if err := rows.Scan(&tag.value, &tag.count); err != nil {
			return nil, err
		}
		values = append(values, tag)
	}
	return values, rows.Err()
}

func (db *database) allTaxonomyValues(blog string, taxonomy string) ([]string, error) {
	rows, err := db.queryPublicTaxonomy(blog, taxonomy, "select distinct value from taxonomy_posts order by value")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values []string
	var value string
	for rows.Next() {
		if err = rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return values, nil
}

package main

import (
	"cmp"
	"database/sql"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
)

const defaultBlogStatsPath = "/statistics"

func (a *goBlog) serveBlogStats(w http.ResponseWriter, r *http.Request) {
	blog, bc := a.getBlog(r)
	canonical := bc.getRelativePath(cmp.Or(bc.BlogStats.Path, defaultBlogStatsPath))
	data, err := a.db.getBlogStats(blog)
	if err != nil {
		a.error("Failed to get blog statistics", "err", err)
		a.serveError(w, r, "", http.StatusInternalServerError)
		return
	}
	a.render(w, r, a.renderBlogStats, &renderData{
		Canonical: a.getFullAddress(canonical),
		Data:      data,
	})
}

const blogStatsSQL = `
select coalesce(published, ''), coalesce(wordcount, 0), coalesce(charcount, 0)
from posts
where status = @status and visibility = @visibility and blog = @blog
`

type blogStatsRow struct {
	Name, Posts, Chars, Words, WordsPerPost string
}

type blogStatsData struct {
	Total  blogStatsRow
	NoDate blogStatsRow
	Years  []blogStatsRow
	Months map[string][]blogStatsRow
}

func (data *blogStatsData) monthlyActivity() (counts map[string]int, busiest string) {
	counts = make(map[string]int)
	for _, year := range data.Years {
		for _, month := range data.Months[year.Name] {
			period := year.Name + "-" + month.Name
			count, _ := strconv.Atoi(month.Posts)
			counts[period] = count
			if count > counts[busiest] {
				busiest = period
			}
		}
	}
	return counts, busiest
}

type blogStatsAggregate struct {
	posts, words, chars int
}

func (a *blogStatsAggregate) add(words, chars int) {
	a.posts++
	a.words += words
	a.chars += chars
}

func (a *blogStatsAggregate) addAggregate(other *blogStatsAggregate) {
	a.posts += other.posts
	a.words += other.words
	a.chars += other.chars
}

func (a *blogStatsAggregate) row(name string) blogStatsRow {
	if a == nil || a.posts == 0 {
		return blogStatsRow{Name: name, Posts: "0", Words: "0", Chars: "0", WordsPerPost: "0"}
	}
	return a.rowWithWordsPerPost(name, int64(math.Round(float64(a.words)/float64(a.posts))))
}

// rowIntegerDivision preserves the previous SQL behavior for year and total rows,
// where sum(words)/sum(posts) was an integer division before round(..., 0).
func (a *blogStatsAggregate) rowIntegerDivision(name string) blogStatsRow {
	if a == nil || a.posts == 0 {
		return blogStatsRow{Name: name, Posts: "0", Words: "0", Chars: "0", WordsPerPost: "0"}
	}
	return a.rowWithWordsPerPost(name, int64(a.words/a.posts))
}

func (a *blogStatsAggregate) rowWithWordsPerPost(name string, wordsPerPost int64) blogStatsRow {
	return blogStatsRow{
		Name:         name,
		Posts:        strconv.Itoa(a.posts),
		Words:        strconv.Itoa(a.words),
		Chars:        strconv.Itoa(a.chars),
		WordsPerPost: strconv.FormatInt(wordsPerPost, 10),
	}
}

func (db *database) getBlogStats(blog string) (data *blogStatsData, err error) {
	// Prevent creating posts while getting stats
	db.pcm.RLock()
	defer db.pcm.RUnlock()
	zeroBlogStatsRow := blogStatsRow{Posts: "0", Words: "0", Chars: "0", WordsPerPost: "0"}
	data = &blogStatsData{
		Total:  zeroBlogStatsRow,
		NoDate: zeroBlogStatsRow,
		Months: map[string][]blogStatsRow{},
	}
	// Query raw rows and aggregate in Go. Parsing the UTC timestamps here keeps
	// time.Local (and timezone changes) working without a SQL callback per row.
	rows, err := db.Query(blogStatsSQL, sql.Named("status", statusPublished), sql.Named("visibility", visibilityPublic), sql.Named("blog", blog))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	total := &blogStatsAggregate{}
	noDate := &blogStatsAggregate{}
	years := map[int]map[int]*blogStatsAggregate{}
	var published string
	var words, chars int
	for rows.Next() {
		if err = rows.Scan(&published, &words, &chars); err != nil {
			return nil, err
		}
		total.add(words, chars)
		year, month, ok := localDateParts(published)
		if !ok {
			noDate.add(words, chars)
			continue
		}
		months := years[year]
		if months == nil {
			months = map[int]*blogStatsAggregate{}
			years[year] = months
		}
		monthAgg := months[month]
		if monthAgg == nil {
			monthAgg = &blogStatsAggregate{}
			months[month] = monthAgg
		}
		monthAgg.add(words, chars)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	// Build result, sorted like the previous SQL query (year desc, month desc)
	yearNumbers := make([]int, 0, len(years))
	for year := range years {
		yearNumbers = append(yearNumbers, year)
	}
	slices.SortFunc(yearNumbers, func(a, b int) int { return cmp.Compare(b, a) })
	for _, yearNumber := range yearNumbers {
		months := years[yearNumber]
		year := fmt.Sprintf("%04d", yearNumber)
		yearAgg := &blogStatsAggregate{}
		monthNumbers := make([]int, 0, len(months))
		for month := range months {
			monthNumbers = append(monthNumbers, month)
		}
		slices.SortFunc(monthNumbers, func(a, b int) int { return cmp.Compare(b, a) })
		for _, monthNumber := range monthNumbers {
			monthAgg := months[monthNumber]
			yearAgg.addAggregate(monthAgg)
			data.Months[year] = append(data.Months[year], monthAgg.row(fmt.Sprintf("%02d", monthNumber)))
		}
		data.Years = append(data.Years, yearAgg.rowIntegerDivision(year))
	}
	data.Total = total.rowIntegerDivision("")
	data.NoDate = noDate.row("")
	return data, nil
}

func localDateParts(published string) (year, month int, ok bool) {
	if published == "" {
		return 0, 0, false
	}
	t, err := parseTime(published)
	if err != nil {
		return 0, 0, false
	}
	t = t.Local()
	return t.Year(), int(t.Month()), true
}

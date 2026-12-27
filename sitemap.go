package main

import (
	"cmp"
	"database/sql"
	"encoding/xml"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/snabb/sitemap"
	"go.goblog.app/app/pkgs/builderpool"
)

const (
	sitemapPath             = "/sitemap.xml"
	sitemapBlogPath         = "/sitemap-blog.xml"
	sitemapBlogFeaturesPath = "/sitemap-blog-features.xml"
	sitemapBlogArchivesPath = "/sitemap-blog-archives.xml"
	sitemapBlogPostsPath    = "/sitemap-blog-posts.xml"
)

var sitemapBlogLeafPaths = []string{sitemapBlogFeaturesPath, sitemapBlogArchivesPath, sitemapBlogPostsPath}

func (a *goBlog) serveSitemap(w http.ResponseWriter, r *http.Request) {
	// Create sitemap
	sm := sitemap.NewSitemapIndex()
	// Add blog sitemaps
	now := time.Now().UTC()
	for _, bc := range a.cfg.Blogs {
		for _, path := range sitemapBlogLeafPaths {
			sm.Add(&sitemap.URL{
				Loc:     a.getFullAddress(bc.getRelativePath(path)),
				LastMod: &now,
			})
		}
	}
	// Write sitemap
	a.writeSitemapXML(w, r, sm)
}

func (a *goBlog) redirectSitemapBlog(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, a.getFullAddress(sitemapPath), http.StatusMovedPermanently)
}

func (a *goBlog) serveSitemapBlogFeatures(w http.ResponseWriter, r *http.Request) {
	// Create sitemap
	sm := sitemap.New()
	// Add features to sitemap
	blog, bc := a.getBlog(r)
	// Home: latest post in blog
	blogLastMod := a.sitemapLastMod(&postsRequestConfig{blogs: []string{blog}})
	sm.Add(&sitemap.URL{
		Loc:     a.getFullAddress(bc.getRelativePath("")),
		LastMod: blogLastMod,
	})
	// Photos
	if pc := bc.Photos; pc != nil && pc.Enabled {
		sm.Add(&sitemap.URL{
			Loc: a.getFullAddress(bc.getRelativePath(cmp.Or(pc.Path, defaultPhotosPath))),
			LastMod: a.sitemapLastMod(&postsRequestConfig{
				blogs:     []string{blog},
				parameter: a.cfg.Micropub.PhotoParam,
			}),
		})
	}
	// Stats
	if bsc := bc.BlogStats; bsc != nil && bsc.Enabled {
		sm.Add(&sitemap.URL{
			Loc:     a.getFullAddress(bc.getRelativePath(cmp.Or(bsc.Path, defaultBlogStatsPath))),
			LastMod: blogLastMod,
		})
	}
	// Blogroll
	if blogrollEnabled, blogrollPath := bc.getBlogrollPath(); blogrollEnabled {
		sm.Add(&sitemap.URL{
			Loc: a.getFullAddress(blogrollPath),
		})
	}
	// Geo map
	if mc := bc.Map; mc != nil && mc.Enabled {
		sm.Add(&sitemap.URL{
			Loc: a.getFullAddress(bc.getRelativePath(cmp.Or(mc.Path, defaultGeoMapPath))),
		})
	}
	// Contact
	if cc := bc.Contact; cc != nil && cc.Enabled {
		sm.Add(&sitemap.URL{
			Loc: a.getFullAddress(bc.getRelativePath(cmp.Or(cc.Path, defaultContactPath))),
		})
	}
	// Write sitemap
	a.writeSitemapXML(w, r, sm)
}

func (a *goBlog) serveSitemapBlogArchives(w http.ResponseWriter, r *http.Request) {
	// Create sitemap
	sm := sitemap.New()
	// Add archives to sitemap
	b, bc := a.getBlog(r)
	sectionLastMods, blogLastMod, err := a.sitemapArchiveLastMods(b)
	if err != nil {
		a.error("Sitemap: Failed to load archive lastmod values", "err", err)
	}
	// Sections
	for _, section := range bc.Sections {
		if section.Name != "" {
			sm.Add(&sitemap.URL{
				Loc:     a.getFullAddress(bc.getRelativePath(section.Name)),
				LastMod: sectionLastMods[section.Name],
			})
		}
	}
	// Taxonomies
	var taxonomyNames []string
	for _, taxonomy := range bc.Taxonomies {
		if taxonomy.Name != "" {
			taxonomyNames = append(taxonomyNames, taxonomy.Name)
		}
	}
	taxonomyValues, err := a.sitemapTaxonomyValues(b, taxonomyNames)
	if err != nil {
		a.error("Sitemap: Failed to load taxonomy values", "err", err)
	}
	for _, taxonomy := range bc.Taxonomies {
		if taxonomy.Name != "" {
			// Taxonomy
			taxPath := bc.getRelativePath("/" + taxonomy.Name)
			sm.Add(&sitemap.URL{
				Loc:     a.getFullAddress(taxPath),
				LastMod: blogLastMod,
			})
			// Values
			a.addSitemapTaxonomyValues(sm, taxPath, taxonomyValues[taxonomy.Name])
		}
	}
	// Write sitemap
	a.writeSitemapXML(w, r, sm)
}

// sitemapArchiveLastMods returns the lastmod per section and for the whole blog
// in a single query instead of one query per section.
func (a *goBlog) sitemapArchiveLastMods(blog string) (map[string]*time.Time, *time.Time, error) {
	rows, err := a.db.Query(`
		select coalesce(section, ''), max(coalesce(nullif(updated, ''), published))
		from posts
		where blog = @blog and status = @status and visibility = @visibility
		group by coalesce(section, '')`,
		sql.Named("blog", blog), sql.Named("status", statusPublished), sql.Named("visibility", visibilityPublic))
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	sectionLastMods := make(map[string]*time.Time)
	var blogLastMod string
	for rows.Next() {
		var section string
		var lastMod sql.NullString
		if err := rows.Scan(&section, &lastMod); err != nil {
			return nil, nil, err
		}
		if lastMod.String > blogLastMod {
			blogLastMod = lastMod.String
		}
		if section != "" {
			if lm := parseSitemapLastMod(lastMod.String); lm != nil {
				sectionLastMods[section] = lm
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return sectionLastMods, parseSitemapLastMod(blogLastMod), nil
}

type sitemapTaxonomyEntry struct {
	value   string
	lastMod string
}

// sitemapTaxonomyValues loads the values and lastmod dates of all taxonomies in
// one query. Window functions and lowerx() callbacks are avoided by grouping
// case-insensitively in Go.
func (a *goBlog) sitemapTaxonomyValues(blog string, taxonomies []string) (map[string][]sitemapTaxonomyEntry, error) {
	if len(taxonomies) == 0 {
		return nil, nil
	}
	query := builderpool.Get()
	defer builderpool.Put(query)
	query.WriteString(`select pp.parameter, pp.value, coalesce(max(coalesce(nullif(p.updated, ''), p.published)), '')
		from posts p join post_parameters pp on pp.path = p.path
		where p.blog = @blog and p.status = @status and p.visibility = @visibility
		and pp.parameter in (`)
	args := make([]any, 0, len(taxonomies)+3)
	args = append(args, sql.Named("blog", blog), sql.Named("status", statusPublished), sql.Named("visibility", visibilityPublic))
	for i, taxonomy := range taxonomies {
		if i > 0 {
			query.WriteString(", ")
		}
		name := "taxonomy" + strconv.Itoa(i)
		query.WriteString("@")
		query.WriteString(name)
		args = append(args, sql.Named(name, taxonomy))
	}
	query.WriteString(`) and pp.value != '' group by pp.parameter, pp.value order by pp.parameter, pp.value`)
	rows, err := a.db.Query(query.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := make(map[string][]sitemapTaxonomyEntry)
	var taxonomy, value, lastMod string
	for rows.Next() {
		if err := rows.Scan(&taxonomy, &value, &lastMod); err != nil {
			return nil, err
		}
		values[taxonomy] = append(values[taxonomy], sitemapTaxonomyEntry{value: value, lastMod: lastMod})
	}
	return values, rows.Err()
}

func (a *goBlog) addSitemapTaxonomyValues(sm *sitemap.Sitemap, taxPath string, values []sitemapTaxonomyEntry) {
	// Keep distinct spellings in the sitemap, but match archive dates case-insensitively.
	lastModByLower := make(map[string]string, len(values))
	for _, entry := range values {
		lower := strings.ToLower(entry.value)
		if entry.lastMod > lastModByLower[lower] {
			lastModByLower[lower] = entry.lastMod
		}
	}
	for _, entry := range values {
		sm.Add(&sitemap.URL{
			Loc:     a.getFullAddress(taxPath + "/" + urlize(entry.value)),
			LastMod: parseSitemapLastMod(lastModByLower[strings.ToLower(entry.value)]),
		})
	}
}

// Serve sitemap with all the blog's posts
func (a *goBlog) serveSitemapBlogPosts(w http.ResponseWriter, r *http.Request) {
	// Create sitemap
	sm := sitemap.New()
	// Request posts
	blog, _ := a.getBlog(r)
	posts, _ := a.getPostsContext(r.Context(), &postsRequestConfig{
		status:             []postStatus{statusPublished},
		visibility:         []postVisibility{visibilityPublic},
		blogs:              []string{blog},
		fetchWithoutParams: true,
	})
	// Add posts to sitemap
	for _, p := range posts {
		sm.Add(&sitemap.URL{
			Loc:     a.fullPostURL(p),
			LastMod: parseSitemapLastMod(cmp.Or(p.Updated, p.Published)),
		})
	}
	// Write sitemap
	a.writeSitemapXML(w, r, sm)
}

func (a *goBlog) writeSitemapXML(w http.ResponseWriter, r *http.Request, sm any) {
	script, err := a.newXMLViewScript("js/xml-view.js").marshal()
	if err != nil {
		a.error("Sitemap: Failed to encode script", "err", err)
		a.serveError(w, r, "", http.StatusInternalServerError)
		return
	}
	a.writeXMLWithViewScript(w, r, script, func(w io.Writer) error {
		return xml.NewEncoder(w).Encode(sm)
	})
}

func parseSitemapLastMod(date string) *time.Time {
	if lastMod := toLocalTime(date); !lastMod.IsZero() {
		return &lastMod
	}
	return nil
}

func (a *goBlog) sitemapLastMod(config *postsRequestConfig) *time.Time {
	// Limit to published posts with public visibility, since those are the only ones that would be included in the sitemap
	config.status = []postStatus{statusPublished}
	config.visibility = []postVisibility{visibilityPublic}
	// Get max of updated and published dates for all posts matching the config
	query, args, err := buildPostsQuery(config, "coalesce(nullif(updated, ''), published) as lm")
	if err != nil {
		return nil
	}
	row, err := a.db.QueryRow("select max(lm) from ("+query+") where lm is not null and lm != ''", args...)
	if err != nil {
		return nil
	}
	var lmStr sql.NullString
	if err := row.Scan(&lmStr); err != nil {
		return nil
	}
	return parseSitemapLastMod(lmStr.String)
}

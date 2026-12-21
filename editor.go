package main

import (
	"cmp"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"

	"github.com/gophertools/requests/v2"
	"go.goblog.app/app/pkgs/bodylimit"
	"go.goblog.app/app/pkgs/bufferpool"
	"go.goblog.app/app/pkgs/contenttype"
	"go.goblog.app/app/pkgs/gpx"
	"go.goblog.app/app/pkgs/minify"
	"go.hacdias.com/indielib/micropub"
	"go.yaml.in/yaml/v4"
)

const editorPath = "/editor"

func (a *goBlog) serveEditor(w http.ResponseWriter, r *http.Request) {
	edrd, err := a.newEditorRenderData(r)
	if err != nil {
		a.serveError(w, r, err.Error(), http.StatusInternalServerError)
		return
	}
	a.render(w, r, a.renderEditor, &renderData{
		Data: edrd,
	})
}

func (a *goBlog) editorSyncEnabled(presetParams map[string][]string) bool {
	return len(presetParams[a.cfg.Micropub.ReplyParam]) == 0
}

func (a *goBlog) newEditorRenderData(r *http.Request) (*editorRenderData, error) {
	presetParams := parsePresetPostParamsFromQuery(r)
	edrd := &editorRenderData{presetParams: presetParams}
	if !a.editorSyncEnabled(presetParams) {
		return edrd, nil
	}
	blog, bc := a.getBlog(r)
	bc.esm.Lock()
	defer bc.esm.Unlock()
	drafts, err := a.ensureEditorDraftLocked(r.Context(), blog)
	if err != nil {
		return nil, err
	}
	edrd.drafts = drafts
	edrd.currentDraftID = drafts.resolveID(normalizeEditorDraftID(r.URL.Query().Get("draft")))
	content, generation, err := a.loadEditorDraftContentAndGeneration(r.Context(), blog, edrd.currentDraftID)
	if err != nil {
		return nil, err
	}
	edrd.initialContent = string(content)
	edrd.draftGeneration = generation
	return edrd, nil
}

func (a *goBlog) serveEditorPost(w http.ResponseWriter, r *http.Request) {
	switch action := r.FormValue("editoraction"); action { //nolint:gosec
	case "loadupdate":
		post, err := a.getPost(r.FormValue("path")) //nolint:gosec
		if err != nil {
			a.serveError(w, r, err.Error(), http.StatusBadRequest)
			return
		}
		edrd, err := a.newEditorRenderData(r)
		if err != nil {
			a.serveError(w, r, err.Error(), http.StatusInternalServerError)
			return
		}
		edrd.updatePostURL = a.fullPostURL(post)
		edrd.updatePostContent = post.contentWithParams()
		a.render(w, r, a.renderEditor, &renderData{
			Data: edrd,
		})
	case "newdraft":
		blog, bc := a.getBlog(r)
		draftID, err := a.createEditorDraft(r.Context(), blog, bc, func(drafts *editorDrafts) {
			a.broadcastEditorDraftList(bc, drafts)
		})
		if err != nil {
			a.serveError(w, r, err.Error(), http.StatusInternalServerError)
			return
		}
		a.redirectToEditorDraft(w, r, bc, draftID)
	case "deletedraft":
		blog, bc := a.getBlog(r)
		draftID, err := a.deleteEditorDraft(r.Context(), blog, bc, r.FormValue("draft"), func(drafts *editorDrafts) { //nolint:gosec
			a.broadcastEditorDraftList(bc, drafts)
		})
		if err != nil {
			a.serveError(w, r, err.Error(), http.StatusInternalServerError)
			return
		}
		a.redirectToEditorDraft(w, r, bc, draftID)
	case "createpost", "updatepost":
		reqBody := map[string]any{}
		var onSuccess func()
		if action == "updatepost" {
			reqBody["action"] = micropub.ActionUpdate
			reqBody["url"] = r.FormValue("url") //nolint:gosec
			reqBody["replace"] = map[string][]string{
				"content":       {r.FormValue("content")}, //nolint:gosec
				"goblog-editor": r.Form["options"],
			}
		} else {
			// Handle files first
			images, gpxString, statusCode, err := a.editorHandleFileAttachments(r)
			if err != nil {
				a.serveError(w, r, err.Error(), statusCode)
				return
			}
			// Then handle the rest of the request
			blog, bc := a.getBlog(r)
			reqBody["type"] = []string{"h-entry"}
			reqBody["properties"] = map[string][]string{
				"content":                 {r.FormValue("content")}, //nolint:gosec
				"blog":                    {blog},
				a.cfg.Micropub.PhotoParam: images,
				gpxParameter:              {gpxString},
			}
			if draftID := normalizeEditorDraftID(r.FormValue("draft")); draftID != "" { //nolint:gosec
				onSuccess = func() {
					a.clearEditorDraftAfterPublish(blog, bc, draftID)
				}
			}
		}
		req, _ := requests.URL("").BodyJSON(reqBody).Request(r.Context())
		a.editorMicropubPost(w, req, false, "", onSuccess)
	case "upload":
		a.editorMicropubPost(w, r, true, "", nil)
	case "delete", "undelete":
		req, _ := requests.URL("").
			Method(http.MethodPost).
			BodyForm(url.Values{"action": {action}, "url": {r.FormValue("url")}}). //nolint:gosec
			Request(r.Context())
		a.editorMicropubPost(w, req, false, r.FormValue("url"), nil) //nolint:gosec
	case "visibility":
		reqBody := map[string]any{}
		reqBody["action"] = micropub.ActionUpdate
		reqBody["url"] = r.FormValue("url")                                                 //nolint:gosec
		reqBody["replace"] = map[string][]string{"visibility": {r.FormValue("visibility")}} //nolint:gosec
		req, _ := requests.URL("").BodyJSON(reqBody).Request(r.Context())
		a.editorMicropubPost(w, req, false, r.FormValue("url"), nil) //nolint:gosec
	case "tts":
		parsedURL, err := url.Parse(r.FormValue("url")) //nolint:gosec
		if err != nil {
			a.serveError(w, r, err.Error(), http.StatusBadRequest)
			return
		}
		post, err := a.getPost(parsedURL.Path)
		if err != nil {
			a.serveError(w, r, err.Error(), http.StatusBadRequest)
			return
		}
		if err = a.createPostTTSAudio(post); err != nil {
			a.serveError(w, r, err.Error(), http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, post.Path, http.StatusFound)
	case "helpgpx":
		err := r.ParseMultipartForm(10 * bodylimit.MB) //nolint:gosec
		if err != nil {
			a.serveError(w, r, err.Error(), http.StatusBadRequest)
			return
		}
		files := r.MultipartForm.File["files"]
		allFileContents := [][]byte{}
		for _, fileHeader := range files {
			file, err := fileHeader.Open()
			if err != nil {
				a.serveError(w, r, err.Error(), http.StatusBadRequest)
				return
			}
			fileContent, err := io.ReadAll(file)
			_ = file.Close()
			if err != nil {
				a.serveError(w, r, err.Error(), http.StatusBadRequest)
				return
			}
			allFileContents = append(allFileContents, fileContent)
		}
		mergedGpx := bufferpool.Get()
		defer bufferpool.Put(mergedGpx)
		err = gpx.MergeGpx(mergedGpx, allFileContents...)
		if err != nil {
			a.serveError(w, r, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set(contentType, contenttype.TextUTF8)
		buf := bufferpool.Get()
		defer bufferpool.Put(buf)
		err = minify.Get().Minify(contenttype.XML, buf, mergedGpx)
		if err != nil {
			a.serveError(w, r, err.Error(), http.StatusBadRequest)
			return
		}
		_ = yaml.NewEncoder(w).Encode(map[string]string{
			"gpx": buf.String(),
		})
	default:
		a.serveError(w, r, "Unknown or missing editoraction", http.StatusBadRequest)
	}
}

func (a *goBlog) redirectToEditorDraft(w http.ResponseWriter, r *http.Request, bc *configBlog, draftID string) {
	target := bc.getRelativePath(editorPath)
	query := r.URL.Query()
	query.Set("draft", draftID)
	if encoded := query.Encode(); encoded != "" {
		target += "?" + encoded
	}
	http.Redirect(w, r, target, http.StatusFound)
}

func (a *goBlog) editorHandleFileAttachments(r *http.Request) (images []string, gpxString string, statusCode int, rerr error) {
	err := r.ParseMultipartForm(10 * bodylimit.MB) //nolint:gosec
	if err != nil {
		return nil, "", http.StatusBadRequest, err
	}
	files := []*multipart.FileHeader{}
	for _, name := range []string{"files1", "files2", "files3"} {
		files = append(files, r.MultipartForm.File[name]...)
	}
	if len(files) > 0 {
		gpxFiles := [][]byte{}
		for _, fileHeader := range files {
			file, err := fileHeader.Open()
			if err != nil {
				return nil, "", http.StatusBadRequest, err
			}
			defer file.Close()
			// Create a new request for each file (if it's a GPX use, collect it first, later merge using the helper)
			if strings.HasSuffix(fileHeader.Filename, ".gpx") {
				fileContent, err := io.ReadAll(file)
				if err != nil {
					return nil, "", http.StatusBadRequest, err
				}
				gpxFiles = append(gpxFiles, fileContent)
				_ = file.Close()
				continue
			}
			// Create a new multipart request with the file and get the location header that is returned
			requestBody := bufferpool.Get()
			defer bufferpool.Put(requestBody)
			mpw := multipart.NewWriter(requestBody)
			part, err := mpw.CreateFormFile("file", fileHeader.Filename)
			if err != nil {
				return nil, "", http.StatusBadRequest, err
			}
			_, err = io.Copy(part, file)
			if err != nil {
				return nil, "", http.StatusBadRequest, err
			}
			err = mpw.Close()
			if err != nil {
				return nil, "", http.StatusBadRequest, err
			}
			req, err := requests.URL("").
				Method(http.MethodPost).
				BodyReader(requestBody).
				Header(contentType, mpw.FormDataContentType()).
				Request(r.Context())
			if err != nil {
				return nil, "", http.StatusBadRequest, err
			}
			recorder := httptest.NewRecorder()
			addAllOAuthScopes(a.getMicropubImplementation().getMediaHandler()).ServeHTTP(recorder, req)
			result := recorder.Result()
			_ = result.Body.Close()
			if result.StatusCode != http.StatusCreated {
				return nil, "", result.StatusCode, fmt.Errorf("failed to upload file")
			}
			location := result.Header.Get("Location")
			if location == "" {
				return nil, "", http.StatusBadRequest, fmt.Errorf("failed to get location header")
			}
			images = append(images, location)
		}
		// Merge the GPX files
		if len(gpxFiles) > 0 {
			mergedGpx := bufferpool.Get()
			defer bufferpool.Put(mergedGpx)
			if err := gpx.MergeGpx(mergedGpx, gpxFiles...); err != nil {
				return nil, "", http.StatusBadRequest, err
			}
			buf := bufferpool.Get()
			defer bufferpool.Put(buf)
			err = minify.Get().Minify(contenttype.XML, buf, mergedGpx)
			if err != nil {
				return nil, "", http.StatusBadRequest, err
			}
			gpxString = buf.String()
		}
	}
	return images, gpxString, 0, nil
}

func (a *goBlog) editorMicropubPost(w http.ResponseWriter, r *http.Request, media bool, redirectSuccess string, onSuccess func()) {
	recorder := httptest.NewRecorder()
	if media {
		addAllOAuthScopes(a.getMicropubImplementation().getMediaHandler()).ServeHTTP(recorder, r)
	} else {
		addAllOAuthScopes(a.getMicropubImplementation().getHandler()).ServeHTTP(recorder, r)
	}
	result := recorder.Result()
	if location := result.Header.Get("Location"); location != "" {
		if result.StatusCode >= 200 && result.StatusCode < 400 && onSuccess != nil {
			onSuccess()
		}
		http.Redirect(w, r, location, http.StatusFound)
		return
	}
	if result.StatusCode >= 200 && result.StatusCode < 400 {
		if onSuccess != nil {
			onSuccess()
		}
		redirectPath := cmp.Or(redirectSuccess, editorPath)
		http.Redirect(w, r, redirectPath, http.StatusFound)
		return
	}
	w.WriteHeader(result.StatusCode)
	_, _ = io.Copy(w, result.Body)
	_ = result.Body.Close()
}

func (*goBlog) editorPostTemplate(blog string, bc *configBlog, presetParams map[string][]string) string {
	builder := bufferpool.Get()
	defer bufferpool.Put(builder)
	marsh := func(param string, preset bool, i any) {
		if _, presetPresent := presetParams[param]; !preset && presetPresent {
			return
		}
		_ = yaml.NewEncoder(builder).Encode(map[string]any{
			param: i,
		})
	}
	builder.WriteString("---\n")
	marsh("blog", false, blog)
	marsh("section", false, bc.DefaultSection)
	marsh("status", false, statusDraft)
	marsh("visibility", false, visibilityPublic)
	marsh("priority", false, 0)
	marsh("slug", false, "")
	marsh("title", false, "")
	for _, t := range bc.Taxonomies {
		marsh(t.Name, false, []string{""})
	}
	for key, param := range presetParams {
		marsh(key, true, param)
	}
	builder.WriteString("---\n")
	return builder.String()
}

func (a *goBlog) editorPostDesc(bc *configBlog) string {
	t := a.ts.GetTemplateStringVariant(bc.Lang, "editorpostdesc")
	paramBuilder, statusBuilder, visibilityBuilder := bufferpool.Get(), bufferpool.Get(), bufferpool.Get()
	defer bufferpool.Put(paramBuilder, statusBuilder, visibilityBuilder)
	for i, param := range []string{
		"published",
		"updated",
		"summary",
		"translationkey",
		"original",
		a.cfg.Micropub.AudioParam,
		a.cfg.Micropub.BookmarkParam,
		a.cfg.Micropub.LikeParam,
		a.cfg.Micropub.LikeTitleParam,
		a.cfg.Micropub.LikeContextParam,
		a.cfg.Micropub.LocationParam,
		a.cfg.Micropub.PhotoParam,
		a.cfg.Micropub.PhotoDescriptionParam,
		a.cfg.Micropub.ReplyParam,
		a.cfg.Micropub.ReplyTitleParam,
		a.cfg.Micropub.ReplyContextParam,
		gpxParameter,
	} {
		if param == "" {
			continue
		}
		if i > 0 {
			paramBuilder.WriteString(", ")
		}
		paramBuilder.WriteByte('`')
		paramBuilder.WriteString(param)
		paramBuilder.WriteByte('`')
	}
	for i, status := range []postStatus{
		statusPublished, statusDraft, statusScheduled,
	} {
		if i > 0 {
			statusBuilder.WriteString(", ")
		}
		statusBuilder.WriteByte('`')
		statusBuilder.WriteString(string(status))
		statusBuilder.WriteByte('`')
	}
	for i, visibility := range []postVisibility{
		visibilityPublic, visibilityUnlisted, visibilityPrivate,
	} {
		if i > 0 {
			visibilityBuilder.WriteString(", ")
		}
		visibilityBuilder.WriteByte('`')
		visibilityBuilder.WriteString(string(visibility))
		visibilityBuilder.WriteByte('`')
	}
	return fmt.Sprintf(t, paramBuilder.String(), "status", "visibility", statusBuilder.String(), visibilityBuilder.String())
}

func parsePresetPostParamsFromQuery(r *http.Request) map[string][]string {
	m := map[string][]string{}
	for key, param := range r.URL.Query() {
		if paramKey, ok := strings.CutPrefix(key, "p:"); ok {
			m[paramKey] = append(m[paramKey], param...)
		}
	}
	return m
}

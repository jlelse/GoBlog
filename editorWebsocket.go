package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
	"uuid"

	ws "github.com/coder/websocket"
	"github.com/samber/lo"
	"go.goblog.app/app/pkgs/bodylimit"
	"go.goblog.app/app/pkgs/bufferpool"
	"go.goblog.app/app/pkgs/contenttype"
	"go.goblog.app/app/pkgs/htmlbuilder"
	"go.goblog.app/app/pkgs/minify"
	"go.goblog.app/app/pkgs/plugintypes"
)

const (
	editorPluginMessagePrefix       = "plugin:"
	editorPluginResultMessagePrefix = "pluginresult:"
)

type editorWSMessage struct {
	prefix string
	data   []byte
}

type editorPluginActionMessage struct {
	ID          string `json:"id"`
	Action      string `json:"action"`
	Start       int    `json:"start"`
	End         int    `json:"end"`
	Data        string `json:"data"`
	ContentHash string `json:"contentHash"`
}

type editorPluginResultMessage struct {
	ID      string  `json:"id"`
	Content *string `json:"content"`
	Cursor  int     `json:"cursor"`
	Data    string  `json:"data"`
	Error   string  `json:"error,omitempty"`
}

type editorWSConnection struct {
	conn      *ws.Conn
	draftID   string
	preview   bool
	sendCh    chan editorWSMessage
	contentMu sync.RWMutex
	content   []byte
	actionWG  sync.WaitGroup
}

func newEditorWSConnection(ctx context.Context, conn *ws.Conn, preview bool) *editorWSConnection {
	ec := &editorWSConnection{
		conn:    conn,
		preview: preview,
		sendCh:  make(chan editorWSMessage, 16),
	}
	go ec.writeLoop(ctx)
	return ec
}

func (ec *editorWSConnection) writeLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case msg := <-ec.sendCh:
			if err := sendEditorMessage(ctx, ec.conn, msg.prefix, msg.data); err != nil {
				_ = ec.conn.CloseNow()
				return
			}
		}
	}
}

func (ec *editorWSConnection) sendText(prefix string, data []byte) bool {
	select {
	case ec.sendCh <- editorWSMessage{prefix: prefix, data: data}:
		return true
	default:
		_ = ec.conn.CloseNow()
		return false
	}
}

func (ec *editorWSConnection) setContent(content []byte) {
	ec.contentMu.Lock()
	defer ec.contentMu.Unlock()
	ec.content = content
}

func (ec *editorWSConnection) contentSnapshot() []byte {
	ec.contentMu.RLock()
	defer ec.contentMu.RUnlock()
	return ec.content
}

func (a *goBlog) serveEditorWebsocket(w http.ResponseWriter, r *http.Request) {
	enablePreview := r.URL.Query().Get("preview") == "1"
	enableSync := r.URL.Query().Get("sync") == "1"
	if !enablePreview && !enableSync {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	// Get blog
	blog, bc := a.getBlog(r)
	// Open websocket connection
	c, err := ws.Accept(w, r, &ws.AcceptOptions{CompressionMode: ws.CompressionContextTakeover})
	if err != nil {
		return
	}
	c.SetReadLimit(10 * bodylimit.MB)
	defer c.Close(ws.StatusNormalClosure, "")
	// Set cancel context
	ctx, cancel := context.WithTimeout(r.Context(), time.Hour*6)
	ec := newEditorWSConnection(ctx, c, enablePreview)
	defer func() {
		cancel()
		ec.actionWG.Wait()
	}()
	// Store connection to be able to send updates
	var connectionID string
	var draftID string
	requestedDraft := normalizeEditorDraftID(r.URL.Query().Get("draft"))
	if enableSync {
		bc.esm.Lock()
		drafts, err := a.ensureEditorDraftLocked(ctx, blog)
		if err != nil {
			bc.esm.Unlock()
			a.error("Failed to ensure editor draft", "err", err)
			return
		}
		draftID = drafts.resolveID(requestedDraft)
		initialState, initialGeneration, err := a.loadEditorDraftContentAndGeneration(ctx, blog, draftID)
		if err != nil {
			bc.esm.Unlock()
			a.error("Failed to load editor draft", "err", err)
			return
		}
		draftList, err := a.editorDraftListMessage(bc.Lang, drafts)
		if err != nil {
			bc.esm.Unlock()
			a.error("Failed to encode editor draft list", "err", err)
			return
		}
		initialRevision := bc.editorDraftRevision(draftID)
		ec.setContent(initialState)
		ec.draftID = draftID
		connectionID = uuid.New().String()
		fallbackDraft := requestedDraft != "" && requestedDraft != draftID
		if fallbackDraft && !ec.sendText("draft:", []byte(draftID)) {
			bc.esm.Unlock()
			return
		}
		if !ec.sendText("draftgen:", []byte(strconv.FormatUint(initialGeneration, 10))) ||
			!ec.sendText("drafts:", draftList) ||
			!ec.sendText("sync:", initialState) {
			bc.esm.Unlock()
			return
		}
		bc.esws.Store(connectionID, ec)
		bc.esm.Unlock()
		defer bc.esws.Delete(connectionID)
		if enablePreview && len(initialState) > 0 {
			previewMessage := a.editorPreviewMessage(blog, initialState)
			bc.esm.Lock()
			if bc.editorDraftRevision(draftID) == initialRevision {
				if _, ok := bc.esws.Load(connectionID); !ok {
					bc.esm.Unlock()
					return
				}
				if !ec.sendText("", previewMessage) {
					bc.esws.Delete(connectionID)
					bc.esm.Unlock()
					return
				}
			}
			bc.esm.Unlock()
		}
	} else if enablePreview {
		// Trigger editor to send content to generate the preview
		if !ec.sendText("", []byte("triggerpreview")) {
			return
		}
	}
	broadcastState := func(content []byte) {
		a.sendNewEditorStateToAllConnections(bc, connectionID, draftID, content)
	}
	// Listen for new messages
	for {
		// Retrieve content
		mt, message, err := c.Reader(ctx)
		if err != nil {
			break
		}
		if mt != ws.MessageText && mt != ws.MessageBinary {
			continue
		}
		messageBytes, err := io.ReadAll(message)
		if err != nil {
			break
		}
		if mt == ws.MessageBinary {
			if bytes.HasPrefix(messageBytes, []byte(editorPluginMessagePrefix)) {
				a.queueEditorPluginAction(ctx, ec, blog, bytes.Clone(messageBytes[len(editorPluginMessagePrefix):]))
				continue
			}
			if !enableSync {
				continue
			}
			saveID, frameDraftID, generation, content, ok := parseEditorSaveMessage(messageBytes)
			if !ok {
				ec.sendText("savefailed:", nil)
				continue
			}
			if string(frameDraftID) != draftID {
				a.sendEditorStaleRecovery(ctx, blog, bc, ec, saveID)
				continue
			}
			ackSent := false
			var savedRevision uint64
			err := a.setEditorDraftContent(ctx, blog, bc, draftID, content, &generation, func(changed bool, revision uint64) {
				savedRevision = revision
				if changed {
					broadcastState(content)
				}
				ackSent = ec.sendText("saved:", saveID)
			})
			if err != nil {
				if errors.Is(err, errEditorDraftStale) {
					a.sendEditorStaleRecovery(ctx, blog, bc, ec, saveID)
					continue
				}
				a.error("Failed to save editor draft", "err", err)
				ec.sendText("savefailed:", saveID)
				if errors.Is(err, errEditorDraftNotFound) {
					break
				}
				if enablePreview && !ec.sendText("", a.editorPreviewMessage(blog, content)) {
					break
				}
				continue
			}
			if !ackSent {
				break
			}
			ec.setContent(content)
			if enablePreview {
				a.broadcastEditorPreview(blog, bc, draftID, content, savedRevision)
			}
			continue
		}
		// Handle format messages
		if strings.HasPrefix(string(messageBytes), "format:") {
			a.handleEditorFormat(ec, messageBytes)
			continue
		}
		if enableSync {
			// Synced editor saves only use the binary save protocol.
			continue
		}
		// Create preview
		if enablePreview {
			ec.setContent(messageBytes)
			if !ec.sendText("", a.editorPreviewMessage(blog, messageBytes)) {
				break
			}
		}
	}
}

// SYNC

func (a *goBlog) sendNewEditorStateToAllConnections(bc *configBlog, origin, draftID string, state []byte) {
	bc.esws.Range(func(key, value any) bool {
		if key == origin {
			return true
		}
		ec, ok := value.(*editorWSConnection)
		if !ok || ec.draftID != draftID {
			return true
		}
		ec.setContent(state)
		if !ec.sendText("sync:", state) {
			bc.esws.Delete(key)
		}
		return true
	})
}

func (a *goBlog) sendNewEditorPreviewToAllConnections(bc *configBlog, draftID string, preview []byte) {
	bc.esws.Range(func(key, value any) bool {
		ec, ok := value.(*editorWSConnection)
		if !ok || ec.draftID != draftID || !ec.preview {
			return true
		}
		if !ec.sendText("", preview) {
			bc.esws.Delete(key)
		}
		return true
	})
}

func (a *goBlog) broadcastEditorPreview(blog string, bc *configBlog, draftID string, content []byte, revision uint64) {
	preview := a.editorPreviewMessage(blog, content)
	bc.esm.Lock()
	defer bc.esm.Unlock()
	if bc.editorDraftRevision(draftID) != revision {
		return
	}
	a.sendNewEditorPreviewToAllConnections(bc, draftID, preview)
}

func (a *goBlog) sendEditorStaleRecovery(ctx context.Context, blog string, bc *configBlog, ec *editorWSConnection, saveID []byte) {
	bc.esm.Lock()
	id, err := strconv.ParseInt(ec.draftID, 10, 64)
	if err != nil {
		bc.esm.Unlock()
		_ = ec.conn.CloseNow()
		return
	}
	exists, err := a.editorDraftExists(ctx, blog, id)
	if err != nil {
		bc.esm.Unlock()
		a.error("Failed to check editor draft", "err", err)
		return
	}
	if !exists {
		ec.sendText("savefailed:", saveID)
		bc.esm.Unlock()
		_ = ec.conn.CloseNow()
		return
	}
	content, generation, err := a.loadEditorDraftContentAndGeneration(ctx, blog, ec.draftID)
	if err != nil {
		bc.esm.Unlock()
		a.error("Failed to load editor draft", "err", err)
		return
	}
	revision := bc.editorDraftRevision(ec.draftID)
	ec.setContent(content)
	ec.sendText("savefailed:", saveID)
	ec.sendText("cleared:", nil)
	ec.sendText("draftgen:", []byte(strconv.FormatUint(generation, 10)))
	ec.sendText("sync:", content)
	bc.esm.Unlock()
	if ec.preview {
		preview := a.editorPreviewMessage(blog, content)
		bc.esm.Lock()
		if bc.editorDraftRevision(ec.draftID) == revision {
			ec.sendText("", preview)
		}
		bc.esm.Unlock()
	}
}

func parseEditorSaveMessage(message []byte) (saveID, draftID []byte, generation uint64, content []byte, ok bool) {
	saveID, rest, found := bytes.Cut(message, []byte{'\n'})
	if !found || !isEditorSaveNumber(saveID) {
		return nil, nil, 0, nil, false
	}
	draftID, rest, found = bytes.Cut(rest, []byte{'\n'})
	if !found || !isEditorSaveNumber(draftID) {
		return nil, nil, 0, nil, false
	}
	generationBytes, content, found := bytes.Cut(rest, []byte{'\n'})
	if !found || !isEditorSaveNumber(generationBytes) {
		return nil, nil, 0, nil, false
	}
	generation, err := strconv.ParseUint(string(generationBytes), 10, 64)
	if err != nil {
		return nil, nil, 0, nil, false
	}
	return saveID, draftID, generation, content, true
}

func isEditorSaveNumber(value []byte) bool {
	if len(value) == 0 || len(value) > 32 {
		return false
	}
	for _, b := range value {
		if b < '0' || b > '9' {
			return false
		}
	}
	return true
}

func sendEditorMessage(ctx context.Context, c *ws.Conn, prefix string, data []byte) error {
	w, err := c.Writer(ctx, ws.MessageText)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(w, prefix); err != nil {
		return errors.Join(err, w.Close())
	}
	if _, err := w.Write(data); err != nil {
		return errors.Join(err, w.Close())
	}
	return w.Close()
}

// EDITOR PLUGINS

func (a *goBlog) queueEditorPluginAction(ctx context.Context, ec *editorWSConnection, blog string, message []byte) {
	ec.actionWG.Go(func() {
		actionCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		a.handleEditorPluginAction(actionCtx, ec, blog, message)
	})
}

// editorContentHash identifies the content revision used for an editor action.
func editorContentHash(content []byte) string {
	hash := uint64(14695981039346656037)
	for _, b := range content {
		hash ^= uint64(b)
		hash *= 1099511628211
	}
	return fmt.Sprintf("%016x", hash)
}

func (a *goBlog) handleEditorPluginAction(ctx context.Context, ec *editorWSConnection, blog string, message []byte) {
	var request editorPluginActionMessage
	response := editorPluginResultMessage{}
	respondError := func(message string) {
		response.Error = message
		a.sendEditorPluginResult(ec, response)
	}
	if err := json.Unmarshal(message, &request); err != nil {
		respondError("Invalid editor action")
		return
	}
	response.ID = request.ID
	content := ec.contentSnapshot()
	contentString := string(content)
	if request.ID == "" || len(request.ID) > 64 || request.Action == "" || len(request.Action) > 128 ||
		len(request.ContentHash) != 16 {
		respondError("Invalid editor action")
		return
	}
	if request.ContentHash != editorContentHash(content) {
		respondError("Editor content changed")
		return
	}
	if request.Start < 0 || request.End < request.Start || request.End > jsLen(contentString) || !utf8.Valid(content) {
		respondError("Invalid editor action")
		return
	}

	action := plugintypes.EditorAction{
		Action:  request.Action,
		Blog:    blog,
		Content: contentString,
		Start:   jsPosToByteOffset(contentString, request.Start),
		End:     jsPosToByteOffset(contentString, request.End),
		Data:    request.Data,
	}
	result, handled, err := a.callEditorPlugins(ctx, action)
	if err != nil {
		response.Error = err.Error()
	} else if !handled {
		response.Error = "Unknown editor action"
	} else if result.Content != nil && (!utf8.ValidString(*result.Content) || result.Cursor < 0 ||
		result.Cursor > len(*result.Content) || (result.Cursor < len(*result.Content) &&
		!utf8.RuneStart((*result.Content)[result.Cursor]))) {
		response.Error = "Invalid editor result"
	} else {
		if result.Content != nil {
			response.Content = result.Content
			response.Cursor = byteOffsetToJsPos(*result.Content, result.Cursor)
		}
		response.Data = result.Data
	}
	a.sendEditorPluginResult(ec, response)
}

func (a *goBlog) callEditorPlugins(ctx context.Context, action plugintypes.EditorAction) (plugintypes.EditorResult, bool, error) {
	type callResult struct {
		result  plugintypes.EditorResult
		handled bool
		err     error
	}
	for i, p := range a.getPlugins(pluginEditorType) {
		editor, ok := p.(plugintypes.Editor)
		if !ok {
			continue
		}
		result, ok := callPluginValue(a, pluginEditorType, i, func() callResult {
			result, handled, err := editor.HandleEditorAction(ctx, action)
			return callResult{result: result, handled: handled, err: err}
		})
		if !ok {
			return plugintypes.EditorResult{}, true, errors.New("editor plugin failed")
		}
		if result.handled {
			if result.err != nil {
				return plugintypes.EditorResult{}, true, result.err
			}
			return result.result, true, nil
		}
	}
	return plugintypes.EditorResult{}, false, nil
}

func (*goBlog) sendEditorPluginResult(ec *editorWSConnection, response editorPluginResultMessage) {
	message, err := json.Marshal(response)
	if err != nil {
		return
	}
	ec.sendText(editorPluginResultMessagePrefix, message)
}

// FORMAT

// jsPosToByteOffset converts a JS UTF-16 code unit position to a byte offset in a UTF-8 Go string.
func jsPosToByteOffset(s string, jsPos int) int {
	if jsPos <= 0 {
		return 0
	}
	units := 0
	for bytePos, r := range s {
		rUnits := 1
		if r > 0xFFFF {
			rUnits = 2
		}
		if units+rUnits > jsPos {
			return bytePos
		}
		units += rUnits
		if units == jsPos {
			continue
		}
	}
	return len(s)
}

// byteOffsetToJsPos converts a UTF-8 byte offset to a JS UTF-16 code unit position.
func byteOffsetToJsPos(s string, byteOff int) int {
	if byteOff <= 0 {
		return 0
	}
	units := 0
	for bytePos, r := range s {
		if bytePos >= byteOff {
			return units
		}
		if r > 0xFFFF {
			units += 2
		} else {
			units++
		}
	}
	return units
}

// jsLen returns the JS string length (UTF-16 code units) of a Go UTF-8 string.
func jsLen(s string) int {
	length := 0
	for _, r := range s {
		if r == utf8.RuneError {
			length++
			continue
		}
		if r > 0xFFFF {
			length += 2
		} else {
			length++
		}
	}
	return length
}

func (a *goBlog) handleEditorFormat(ec *editorWSConnection, msg []byte) {
	// Parse: format:<action>:<start>:<end>:<content>
	parts := strings.SplitN(string(msg), ":", 5)
	if len(parts) < 5 {
		return
	}
	action := parts[1]
	jsStart, err := strconv.Atoi(parts[2])
	if err != nil {
		return
	}
	jsEnd, err := strconv.Atoi(parts[3])
	if err != nil {
		return
	}
	content := parts[4]

	if l := jsLen(content); jsStart > l || jsEnd > l || jsStart > jsEnd {
		return
	}

	// Convert JS UTF-16 code unit positions to UTF-8 byte offsets
	start := jsPosToByteOffset(content, jsStart)
	end := jsPosToByteOffset(content, jsEnd)

	if start > len(content) || end > len(content) {
		return
	}

	selected := content[start:end]
	var replacement string
	var cursorOffset, cursorOffsetSelected int

	switch action {
	case "bold":
		replacement = "**" + selected + "**"
		cursorOffset, cursorOffsetSelected = 2, len(replacement)
	case "italic":
		replacement = "*" + selected + "*"
		cursorOffset, cursorOffsetSelected = 1, len(replacement)
	case "strikethrough":
		replacement = "~~" + selected + "~~"
		cursorOffset, cursorOffsetSelected = 2, len(replacement)
	case "link":
		replacement = "[" + selected + "]()"
		cursorOffset, cursorOffsetSelected = 1, len(selected)+3
	default:
		return
	}

	newContent := content[:start] + replacement + content[end:]
	byteCursor := start + lo.If(start == end, cursorOffset).Else(cursorOffsetSelected)

	ec.setContent([]byte(newContent))
	// Send formatted content back with JS cursor position
	ec.sendText("formatted:", fmt.Appendf(nil, "%s:%d", newContent, byteOffsetToJsPos(newContent, byteCursor)))
}

// PREVIEW

func (a *goBlog) editorPreviewMessage(blog string, md []byte) []byte {
	out := bufferpool.Get()
	defer bufferpool.Put(out)
	out.WriteString("preview:")
	// Create preview post
	p := &post{
		Blog:    blog,
		Content: string(md),
	}
	if err := a.processContentAndParameters(p); err != nil {
		out.WriteString(err.Error())
		return bytes.Clone(out.Bytes())
	}
	if err := a.checkPost(p, true, true); err != nil {
		out.WriteString(err.Error())
		return bytes.Clone(out.Bytes())
	}
	if t := p.Title(); t != "" {
		p.RenderedTitle = a.renderMdTitle(t)
	}
	// Render post (using post's blog config)
	htmlBuf := bufferpool.Get()
	defer bufferpool.Put(htmlBuf)
	a.renderEditorPreview(htmlbuilder.NewHTMLBuilder(htmlBuf), a.getBlogFromPost(p), p)
	_ = minify.Get().Minify(contenttype.HTMLUTF8, out, htmlBuf)
	return bytes.Clone(out.Bytes())
}

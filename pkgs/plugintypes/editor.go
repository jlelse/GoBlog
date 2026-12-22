package plugintypes

import "context"

// EditorAction describes a server-side action requested by an editor plugin.
// GoBlog supplies Content from its server-side editor state. Start and End are
// UTF-8 byte offsets into Content. Data is plugin-defined.
type EditorAction struct {
	Action  string
	Blog    string
	Content string
	Start   int
	End     int
	Data    string
}

// EditorResult contains an optional edit and plugin-defined response data.
// A nil Content leaves the editor unchanged. Otherwise, Content is the complete
// edited text and Cursor is a UTF-8 byte offset into it.
type EditorResult struct {
	Content *string
	Cursor  int
	Data    string
}

// Editor is implemented by plugins that handle server-side editor actions.
// Handled is false when the action belongs to another plugin. The first plugin
// that handles an action wins.
type Editor interface {
	HandleEditorAction(ctx context.Context, action EditorAction) (result EditorResult, handled bool, err error)
}

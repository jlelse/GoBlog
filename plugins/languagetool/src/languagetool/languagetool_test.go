package languagetool

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.goblog.app/app/pkgs/plugintypes"
)

func TestHandleEditorAction(t *testing.T) {
	p := &plugin{}
	result, handled, err := p.HandleEditorAction(context.Background(), plugintypes.EditorAction{
		Action:  replaceAction,
		Content: "Hello 😀 World",
		Start:   11,
		End:     16,
		Data:    "Go🙂",
	})
	require.NoError(t, err)
	assert.True(t, handled)
	require.NotNil(t, result.Content)
	assert.Equal(t, "Hello 😀 Go🙂", *result.Content)
	assert.Equal(t, 17, result.Cursor)

	result, handled, err = p.HandleEditorAction(context.Background(), plugintypes.EditorAction{
		Action:  replaceAction,
		Content: "delete me",
		End:     len("delete me"),
	})
	require.NoError(t, err)
	assert.True(t, handled)
	require.NotNil(t, result.Content)
	assert.Empty(t, *result.Content)
	assert.Zero(t, result.Cursor)

	_, handled, err = p.HandleEditorAction(context.Background(), plugintypes.EditorAction{Action: "other"})
	require.NoError(t, err)
	assert.False(t, handled)

	_, handled, err = p.HandleEditorAction(context.Background(), plugintypes.EditorAction{
		Action: replaceAction, Content: "text", Start: 3, End: 2,
	})
	require.Error(t, err)
	assert.True(t, handled)
}

func TestFrontmatterEnd(t *testing.T) {
	content := "---\ntitle: 😀\n---\nBody"
	offset := frontmatterEnd(content)
	assert.Equal(t, "Body", content[offset:])
	assert.Equal(t, 2, utf16Len("😀"))
	assert.Zero(t, frontmatterEnd("---\ntitle: Unclosed\nBody"))
}

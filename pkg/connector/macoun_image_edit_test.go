package connector

import (
	"encoding/json"
	"testing"

	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

func TestOutboundSystemEditJSON(t *testing.T) {
	media := &event.MessageEventContent{
		MsgType:  event.MsgImage,
		Body:     "photo.jpg",
		FileName: "photo.jpg",
		URL:      "mxc://example.org/fixed",
		Info:     &event.FileInfo{MimeType: "image/jpeg", Width: 768, Height: 768, Size: 81082},
	}
	media.SetEdit(id.EventID("$orig"))
	raw, err := json.Marshal(systemEditContent(media))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got["com.beeper.dont_render_edited"] != true {
		t.Fatalf("missing dont_render_edited: %s", raw)
	}
	nc, _ := got["m.new_content"].(map[string]any)
	if nc == nil || nc["url"] != "mxc://example.org/fixed" || nc["msgtype"] != "m.image" {
		t.Fatalf("m.new_content lost the media: %s", raw)
	}
	rel, _ := got["m.relates_to"].(map[string]any)
	if rel == nil || rel["rel_type"] != "m.replace" || rel["event_id"] != "$orig" {
		t.Fatalf("not a replace of $orig: %s", raw)
	}
}

func TestOutboundAwaitFixedImage(t *testing.T) {
	ch := make(chan *event.MessageEventContent, 1)
	want := &event.MessageEventContent{URL: "mxc://example.org/fixed"}
	ch <- want
	if got := awaitFixedImage(ch); got != want {
		t.Fatalf("got %v, want the delivered media", got)
	}
	failed := make(chan *event.MessageEventContent, 1)
	failed <- nil
	if got := awaitFixedImage(failed); got != nil {
		t.Fatalf("a failed upload must yield nil, got %v", got)
	}
}

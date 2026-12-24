package store_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
)

func TestAttachmentSourcePathSurvivesStoreAndBroadcastCopy(t *testing.T) {
	f := newFixture(t)
	source := "/home/user/repo/docs/proposals/plan.md"
	a, err := f.CreateAttachment(f.ctx, store.NewAttachment{Filename: "plan.md", MediaType: "text/markdown", SizeBytes: 10,
		SHA256: strings.Repeat("ab", 32), UploadedByKind: store.FromOwner, UploadedByID: "owner", SourcePath: &source})
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.GetAttachment(f.ctx, a.ID)
	if err != nil || got.SourcePath == nil || *got.SourcePath != source {
		t.Fatalf("source path not stored: %v", err)
	}
	seq, err := f.NextSenderSeq(f.ctx, store.FromOwner, "owner")
	if err != nil {
		t.Fatal(err)
	}
	msg, _, err := f.CreateMessage(f.ctx, store.NewMessage{Address: "owner", FromKind: store.FromOwner, FromID: "owner", SenderSeq: seq, Kind: store.MsgNotice, Body: "Plan"})
	if err != nil {
		t.Fatal(err)
	}
	copied, err := f.CopyAttachments(f.ctx, []store.Attachment{got}, msg.ID)
	if err != nil || len(copied) != 1 || copied[0].SourcePath == nil || *copied[0].SourcePath != source {
		t.Fatalf("source path not copied: %v", err)
	}
}

package store

import (
	"errors"
	"os"
	"testing"
)

func TestMoveTicketCarriesSubtasksImagesAndPrompts(t *testing.T) {
	st := openTestStore(t)
	src, err := st.CreateProject(CreateProjectInput{Name: "Source", Folder: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	dst, err := st.CreateProject(CreateProjectInput{Name: "Target", Folder: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	image, err := st.SaveChatAttachment(src.ID, "shot.png", "iVBORw0KGgo=")
	if err != nil {
		t.Fatal(err)
	}
	parent, err := st.CreateTicket(CreateTicketInput{
		ProjectID: src.ID, Title: "Parent", Status: StatusInProgress,
		Importance: ImportanceCrucial, Urgency: UrgencyToday, Images: []ChatAttachment{image},
	})
	if err != nil {
		t.Fatal(err)
	}
	child, err := st.CreateTicket(CreateTicketInput{
		ProjectID: src.ID, ParentID: &parent.ID, Title: "Child", Status: StatusTodo,
		Importance: ImportanceValuable, Urgency: UrgencyLater,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordTicketPrompt(parent.ID, "do it", "done"); err != nil {
		t.Fatal(err)
	}

	if _, err := st.MoveTicket(child.ID, dst.ID); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("moving a subtask alone: %v", err)
	}
	if _, err := st.MoveTicket(parent.ID, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("moving to a missing project: %v", err)
	}

	moved, err := st.MoveTicket(parent.ID, dst.ID)
	if err != nil {
		t.Fatal(err)
	}
	if moved.ProjectID != dst.ID || moved.Status != StatusInProgress || moved.Title != "Parent" || moved.CreatedAt != parent.CreatedAt {
		t.Fatalf("moved ticket: %+v", moved)
	}
	if len(moved.Images) != 1 || moved.Images[0].URL != "/chat-assets/"+dst.ID+"/"+image.FileName {
		t.Fatalf("moved images: %+v", moved.Images)
	}
	if _, err := st.ResolveChatAttachmentPath(dst.ID, image.FileName); err != nil {
		t.Fatalf("image not copied: %v", err)
	}
	if _, err := st.ResolveChatAttachmentPath(src.ID, image.FileName); err != nil {
		t.Fatalf("source image removed: %v", err)
	}
	subtasks, err := st.ListSubtasks(parent.ID)
	if err != nil || len(subtasks) != 1 || subtasks[0].ProjectID != dst.ID {
		t.Fatalf("subtasks: %+v, %v", subtasks, err)
	}
	prompts, err := st.ListTicketPrompts(parent.ID)
	if err != nil || len(prompts) != 1 {
		t.Fatalf("prompts: %+v, %v", prompts, err)
	}
	if left, _ := st.ListProjectTickets(src.ID); len(left) != 0 {
		t.Fatalf("source still lists tickets: %+v", left)
	}
	if got, _ := st.ListProjectTickets(dst.ID); len(got) != 1 || got[0].ID != parent.ID {
		t.Fatalf("target tickets: %+v", got)
	}

	// The moved ticket stays editable with its rewritten image URLs.
	if _, err := st.UpdateTicket(parent.ID, UpdateTicketInput{
		Title: "Parent", Status: StatusDone, Importance: ImportanceCrucial, Urgency: UrgencyToday, Images: moved.Images,
	}); err != nil {
		t.Fatalf("edit after move: %v", err)
	}

	// Moving to the same project is a no-op.
	same, err := st.MoveTicket(parent.ID, dst.ID)
	if err != nil || same.ProjectID != dst.ID {
		t.Fatalf("same-project move: %+v, %v", same, err)
	}
}

func TestMoveTicketFailsWithoutTouchingDBWhenImageMissing(t *testing.T) {
	st := openTestStore(t)
	src, _ := st.CreateProject(CreateProjectInput{Name: "Source", Folder: t.TempDir()})
	dst, _ := st.CreateProject(CreateProjectInput{Name: "Target", Folder: t.TempDir()})
	image, err := st.SaveChatAttachment(src.ID, "gone.png", "iVBORw0KGgo=")
	if err != nil {
		t.Fatal(err)
	}
	tk, err := st.CreateTicket(CreateTicketInput{
		ProjectID: src.ID, Title: "Lost image", Status: StatusTodo,
		Importance: ImportanceValuable, Urgency: UrgencyLater, Images: []ChatAttachment{image},
	})
	if err != nil {
		t.Fatal(err)
	}
	path, _ := st.ResolveChatAttachmentPath(src.ID, image.FileName)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := st.MoveTicket(tk.ID, dst.ID); err == nil {
		t.Fatal("expected move to fail")
	}
	if got, _ := st.GetTicket(tk.ID); got.ProjectID != src.ID {
		t.Fatalf("ticket moved despite failure: %+v", got)
	}
}

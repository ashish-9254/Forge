package server

import (
	"context"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	commonpb "tracker/gen/go/common"
	trackerpb "tracker/gen/go/tracker"
)

func day(year, month, dayOfMonth int32) *commonpb.Date {
	return &commonpb.Date{Year: year, Month: month, Day: dayOfMonth}
}

func isDay(d *commonpb.Date, year, month, dayOfMonth int32) bool {
	return d != nil && d.GetYear() == year && d.GetMonth() == month && d.GetDay() == dayOfMonth
}

func mustMilestone(t *testing.T, sc scene, name string, due *commonpb.Date) *trackerpb.Milestone {
	t.Helper()
	m, err := sc.srv.CreateMilestone(mentorOf(sc.riya), &trackerpb.CreateMilestoneRequest{Project: sc.key, Name: name, DueDate: due})
	if err != nil {
		t.Fatalf("create milestone %q: %v", name, err)
	}
	return m
}

func mustLabel(t *testing.T, sc scene, name, color string) *trackerpb.Label {
	t.Helper()
	l, err := sc.srv.CreateLabel(mentorOf(sc.riya), &trackerpb.CreateLabelRequest{Project: sc.key, Name: name, Color: color})
	if err != nil {
		t.Fatalf("create label %q: %v", name, err)
	}
	return l
}

// otherProject creates a second project, led by Sana, and returns its key.
func otherProject(t *testing.T, sc scene) string {
	t.Helper()
	key := newKey()
	mustCreate(t, adminCtx(sc.admin), sc.srv, &trackerpb.CreateProjectRequest{Key: key, Name: "Led by Sana", LeadId: idOf(sc.sana)})
	return key
}

func archiveProject(t *testing.T, sc scene) {
	t.Helper()
	execSQL(t, sc, `update projects set status = 'archived' where key = $1`, sc.key)
}

// ---- milestones ----

func TestMentorsCreateMilestonesAndMembersListThemByDate(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	mustMilestone(t, sc, "  Later ", day(2027, 3, 1))
	mustMilestone(t, sc, "Undated", nil)
	sooner := mustMilestone(t, sc, "Sooner", day(2027, 1, 1))

	if sooner.GetName() != "Sooner" || !isDay(sooner.GetDueDate(), 2027, 1, 1) || sooner.GetProjectId() == "" ||
		sooner.GetTotalTasks() != 0 || sooner.GetDoneTasks() != 0 {
		t.Fatalf("unexpected milestone %v", sooner)
	}
	resp, err := sc.srv.ListMilestones(developerOf(sc.aman), &trackerpb.ListMilestonesRequest{Project: sc.key})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, m := range resp.GetMilestones() {
		names = append(names, m.GetName())
	}
	if !slices.Equal(names, []string{"Sooner", "Later", "Undated"}) {
		t.Fatalf("expected dated milestones first by date, then undated, got %v", names)
	}
}

func TestMilestoneNamesAreUniqueIgnoringCasePerProject(t *testing.T) {
	sc := newScene(t)
	other := otherProject(t, sc)
	mustMilestone(t, sc, "Beta", nil)

	_, err := sc.srv.CreateMilestone(mentorOf(sc.riya), &trackerpb.CreateMilestoneRequest{Project: sc.key, Name: " BETA "})

	wantCode(t, err, codes.AlreadyExists)
	if _, err := sc.srv.CreateMilestone(mentorOf(sc.sana), &trackerpb.CreateMilestoneRequest{Project: other, Name: "Beta"}); err != nil {
		t.Fatalf("the same name in another project is fine: %v", err)
	}
}

func TestMilestoneUpdates(t *testing.T) {
	sc := newScene(t)
	ctx := mentorOf(sc.riya)
	beta := mustMilestone(t, sc, "Beta", day(2027, 2, 1))
	update := func(req *trackerpb.UpdateMilestoneRequest) (*trackerpb.Milestone, error) {
		req.Id = beta.GetId()
		return sc.srv.UpdateMilestone(ctx, req)
	}

	renamed, err := update(&trackerpb.UpdateMilestoneRequest{Name: strPtr(" Beta release ")})
	if err != nil || renamed.GetName() != "Beta release" || !isDay(renamed.GetDueDate(), 2027, 2, 1) {
		t.Fatalf("a rename should keep the date, got %v, %v", renamed, err)
	}
	moved, err := update(&trackerpb.UpdateMilestoneRequest{DueDate: day(2027, 3, 1)})
	if err != nil || moved.GetName() != "Beta release" || !isDay(moved.GetDueDate(), 2027, 3, 1) {
		t.Fatalf("a new date should keep the name, got %v, %v", moved, err)
	}
	cleared, err := update(&trackerpb.UpdateMilestoneRequest{DueDate: &commonpb.Date{}})
	if err != nil || cleared.GetDueDate() != nil || cleared.GetName() != "Beta release" {
		t.Fatalf("an empty date should clear the date, got %v, %v", cleared, err)
	}
	same, err := update(&trackerpb.UpdateMilestoneRequest{})
	if err != nil || same.GetName() != "Beta release" || same.GetDueDate() != nil {
		t.Fatalf("changing nothing should return the milestone as it is, got %v, %v", same, err)
	}

	alpha := mustMilestone(t, sc, "Alpha", nil)
	_, err = sc.srv.UpdateMilestone(ctx, &trackerpb.UpdateMilestoneRequest{Id: alpha.GetId(), Name: strPtr("BETA RELEASE")})
	wantCode(t, err, codes.AlreadyExists)
}

func TestWhoMayChangeMilestones(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	m := mustMilestone(t, sc, "Beta", nil)
	newReq := &trackerpb.CreateMilestoneRequest{Project: sc.key, Name: "Gamma"}
	rename := &trackerpb.UpdateMilestoneRequest{Id: m.GetId(), Name: strPtr("Renamed")}

	refused := map[string]struct {
		ctx  context.Context
		code codes.Code
	}{
		"a developer of the project":    {developerOf(sc.aman), codes.PermissionDenied},
		"a mentor of another project":   {mentorOf(sc.sana), codes.NotFound},
		"a token limited to tasks:read": {callerCtx(idOf(sc.riya), []string{"tasks:read"}, "mentor"), codes.PermissionDenied},
	}
	for who, c := range refused {
		if _, err := sc.srv.CreateMilestone(c.ctx, newReq); status.Code(err) != c.code {
			t.Errorf("%s creating: expected %v, got %v", who, c.code, err)
		}
		if _, err := sc.srv.UpdateMilestone(c.ctx, rename); status.Code(err) != c.code {
			t.Errorf("%s renaming: expected %v, got %v", who, c.code, err)
		}
	}
	_, err := sc.srv.ListMilestones(mentorOf(sc.sana), &trackerpb.ListMilestonesRequest{Project: sc.key})
	wantCode(t, err, codes.NotFound)
	_, err = sc.srv.ListMilestones(callerCtx(idOf(sc.riya), []string{"tasks:write"}, "mentor"), &trackerpb.ListMilestonesRequest{Project: sc.key})
	wantCode(t, err, codes.PermissionDenied)

	if _, err := sc.srv.CreateMilestone(adminCtx(sc.admin), newReq); err != nil {
		t.Fatalf("an admin outside the project may create milestones: %v", err)
	}
	withToken := callerCtx(idOf(sc.riya), []string{"tasks:write"}, "mentor")
	if _, err := sc.srv.CreateMilestone(withToken, &trackerpb.CreateMilestoneRequest{Project: sc.key, Name: "Delta"}); err != nil {
		t.Fatalf("a token with tasks:write may create milestones: %v", err)
	}

	archiveProject(t, sc)
	_, err = sc.srv.CreateMilestone(adminCtx(sc.admin), &trackerpb.CreateMilestoneRequest{Project: sc.key, Name: "Epsilon"})
	wantCode(t, err, codes.FailedPrecondition)
	_, err = sc.srv.UpdateMilestone(adminCtx(sc.admin), rename)
	wantCode(t, err, codes.FailedPrecondition)
	resp, err := sc.srv.ListMilestones(adminCtx(sc.admin), &trackerpb.ListMilestonesRequest{Project: sc.key})
	if err != nil || len(resp.GetMilestones()) != 3 {
		t.Fatalf("an archived project can still be read, and should hold Beta, Gamma and Delta, got %v, %v", resp, err)
	}
}

func TestInvalidMilestoneRequests(t *testing.T) {
	sc := newScene(t)
	ctx := mentorOf(sc.riya)
	m := mustMilestone(t, sc, "Beta", nil)
	missing := "00000000-0000-4000-8000-000000000001"
	create := func(project, name string, due *commonpb.Date) error {
		_, err := sc.srv.CreateMilestone(ctx, &trackerpb.CreateMilestoneRequest{Project: project, Name: name, DueDate: due})
		return err
	}
	update := func(req *trackerpb.UpdateMilestoneRequest) error {
		_, err := sc.srv.UpdateMilestone(ctx, req)
		return err
	}

	wantCode(t, create(sc.key, "  ", nil), codes.InvalidArgument)
	wantCode(t, create(sc.key, strings.Repeat("x", 101), nil), codes.InvalidArgument)
	wantCode(t, create(sc.key, "Gamma", day(2027, 2, 30)), codes.InvalidArgument)
	wantCode(t, create(sc.key, "Gamma", day(1999, 1, 1)), codes.InvalidArgument)
	wantCode(t, create("  ", "Gamma", nil), codes.InvalidArgument)
	wantCode(t, create(newKey(), "Gamma", nil), codes.NotFound)
	wantCode(t, update(&trackerpb.UpdateMilestoneRequest{Id: "beta"}), codes.InvalidArgument)
	wantCode(t, update(&trackerpb.UpdateMilestoneRequest{Id: missing, Name: strPtr("x")}), codes.NotFound)
	wantCode(t, update(&trackerpb.UpdateMilestoneRequest{Id: m.GetId(), Name: strPtr(" ")}), codes.InvalidArgument)
	wantCode(t, update(&trackerpb.UpdateMilestoneRequest{Id: m.GetId(), DueDate: day(2027, 13, 1)}), codes.InvalidArgument)
}

// ---- labels ----

func TestMentorsCreateLabelsAndMembersListThemByName(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	mustLabel(t, sc, "docs", "")
	bug := mustLabel(t, sc, "Bug", "#FF0000")
	mustLabel(t, sc, "alpha", "")

	if bug.GetColor() != "#ff0000" || bug.GetProjectId() == "" {
		t.Fatalf("the color should be stored in lower case, got %v", bug)
	}
	resp, err := sc.srv.ListLabels(developerOf(sc.aman), &trackerpb.ListLabelsRequest{Project: sc.key})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, l := range resp.GetLabels() {
		names = append(names, l.GetName())
	}
	if !slices.Equal(names, []string{"alpha", "Bug", "docs"}) {
		t.Fatalf("expected labels by name ignoring case, got %v", names)
	}
}

func TestLabelNamesAreUniqueIgnoringCasePerProject(t *testing.T) {
	sc := newScene(t)
	other := otherProject(t, sc)
	mustLabel(t, sc, "bug", "")

	_, err := sc.srv.CreateLabel(mentorOf(sc.riya), &trackerpb.CreateLabelRequest{Project: sc.key, Name: " BUG "})

	wantCode(t, err, codes.AlreadyExists)
	if _, err := sc.srv.CreateLabel(mentorOf(sc.sana), &trackerpb.CreateLabelRequest{Project: other, Name: "bug"}); err != nil {
		t.Fatalf("the same name in another project is fine: %v", err)
	}
}

func TestLabelUpdates(t *testing.T) {
	sc := newScene(t)
	ctx := mentorOf(sc.riya)
	l := mustLabel(t, sc, "bug", "#ff0000")
	update := func(req *trackerpb.UpdateLabelRequest) (*trackerpb.Label, error) {
		req.Id = l.GetId()
		return sc.srv.UpdateLabel(ctx, req)
	}

	renamed, err := update(&trackerpb.UpdateLabelRequest{Name: strPtr("defect")})
	if err != nil || renamed.GetName() != "defect" || renamed.GetColor() != "#ff0000" {
		t.Fatalf("a rename should keep the color, got %v, %v", renamed, err)
	}
	recolored, err := update(&trackerpb.UpdateLabelRequest{Color: strPtr("#00FF00")})
	if err != nil || recolored.GetName() != "defect" || recolored.GetColor() != "#00ff00" {
		t.Fatalf("a new color should keep the name, got %v, %v", recolored, err)
	}
	cleared, err := update(&trackerpb.UpdateLabelRequest{Color: strPtr("")})
	if err != nil || cleared.GetColor() != "" || cleared.GetName() != "defect" {
		t.Fatalf("an empty color should clear it, got %v, %v", cleared, err)
	}
	same, err := update(&trackerpb.UpdateLabelRequest{})
	if err != nil || same.GetName() != "defect" {
		t.Fatalf("changing nothing should return the label as it is, got %v, %v", same, err)
	}

	mustLabel(t, sc, "docs", "")
	_, err = update(&trackerpb.UpdateLabelRequest{Name: strPtr("DOCS")})
	wantCode(t, err, codes.AlreadyExists)
	_, err = update(&trackerpb.UpdateLabelRequest{Name: strPtr(" ")})
	wantCode(t, err, codes.InvalidArgument)
	_, err = update(&trackerpb.UpdateLabelRequest{Color: strPtr("red")})
	wantCode(t, err, codes.InvalidArgument)
}

func TestLabelDeletionAndWhoMayDoIt(t *testing.T) {
	sc := newScene(t)
	mustAdd(t, sc.srv, mentorOf(sc.riya), sc.key, sc.aman, asDeveloper)
	l := mustLabel(t, sc, "bug", "")
	del := func(ctx context.Context) error {
		_, err := sc.srv.DeleteLabel(ctx, &trackerpb.DeleteLabelRequest{Id: l.GetId()})
		return err
	}

	wantCode(t, del(developerOf(sc.aman)), codes.PermissionDenied)
	wantCode(t, del(mentorOf(sc.sana)), codes.NotFound)
	wantCode(t, del(callerCtx(idOf(sc.riya), []string{"tasks:read"}, "mentor")), codes.PermissionDenied)
	archiveProject(t, sc)
	wantCode(t, del(mentorOf(sc.riya)), codes.FailedPrecondition)
	execSQL(t, sc, `update projects set status = 'active' where key = $1`, sc.key)

	if err := del(mentorOf(sc.riya)); err != nil {
		t.Fatal(err)
	}
	wantCode(t, del(mentorOf(sc.riya)), codes.NotFound)
	resp, err := sc.srv.ListLabels(mentorOf(sc.riya), &trackerpb.ListLabelsRequest{Project: sc.key})
	if err != nil || len(resp.GetLabels()) != 0 {
		t.Fatalf("the label should be gone, got %v, %v", resp, err)
	}
	_, err = sc.srv.DeleteLabel(mentorOf(sc.riya), &trackerpb.DeleteLabelRequest{Id: "bug"})
	wantCode(t, err, codes.InvalidArgument)
}

func TestInvalidLabelRequests(t *testing.T) {
	sc := newScene(t)
	ctx := mentorOf(sc.riya)
	missing := "00000000-0000-4000-8000-000000000001"
	create := func(project, name, color string) error {
		_, err := sc.srv.CreateLabel(ctx, &trackerpb.CreateLabelRequest{Project: project, Name: name, Color: color})
		return err
	}

	wantCode(t, create(sc.key, "", ""), codes.InvalidArgument)
	wantCode(t, create(sc.key, strings.Repeat("x", 51), ""), codes.InvalidArgument)
	wantCode(t, create(sc.key, "bug", "red"), codes.InvalidArgument)
	wantCode(t, create(sc.key, "bug", "#abc"), codes.InvalidArgument)
	wantCode(t, create("  ", "bug", ""), codes.InvalidArgument)
	wantCode(t, create(newKey(), "bug", ""), codes.NotFound)
	_, err := sc.srv.UpdateLabel(ctx, &trackerpb.UpdateLabelRequest{Id: "x"})
	wantCode(t, err, codes.InvalidArgument)
	_, err = sc.srv.UpdateLabel(ctx, &trackerpb.UpdateLabelRequest{Id: missing, Name: strPtr("x")})
	wantCode(t, err, codes.NotFound)
}

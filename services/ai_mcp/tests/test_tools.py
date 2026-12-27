from conftest import AMAN, RIYA
from stubs import tracker_pb2 as pb


def test_list_tasks_acts_as_the_mentor_and_translates_names(forge):
    result = forge.call("list_tasks", project="CHK", assignee="aman", reviewer="me", limit=500)

    out = result["structuredContent"]
    assert out["summary"] == "1 task (more with next_cursor)"
    assert out["tasks"][0]["state"] == "in_progress"
    assert out["tasks"][0]["priority"] == "high"
    assert out["tasks"][0]["assignee"] is None
    assert out["next_cursor"] == "next"
    sent = forge.tracker.requests[-1]
    assert (sent.assignee_id, sent.reviewer_id, sent.page_size) == (AMAN, RIYA, 100)
    assert forge.tracker.metadata[-1]["authorization"] == "Bearer internal-token"
    assert forge.tracker.metadata[-1]["x-correlation-id"]


def test_an_ambiguous_name_returns_the_candidates(forge):
    result = forge.call("list_tasks", project="CHK", assignee="ama")

    assert result["isError"]
    text = result["content"][0]["text"]
    assert "Aman" in text and "Amar" in text


def test_a_person_with_two_roles_is_listed_once(forge):
    members = forge.call("list_project_members", project="CHK")["structuredContent"]["members"]

    assert [m["name"] for m in members] == ["Riya", "Aman", "Amar"]
    assert members[0]["roles"] == ["mentor", "developer"]


def test_my_tasks_leaves_out_finished_work(forge):
    forge.call("my_tasks")

    sent = forge.tracker.requests[-1]
    assert sent.assigned_to_me
    assert pb.TASK_STATE_DONE not in sent.states
    assert pb.TASK_STATE_CANCELLED not in sent.states
    assert len(sent.states) == 5


def test_a_missing_task_says_what_to_do(forge):
    result = forge.call("get_task", task="CHK-99")

    assert result["isError"]
    assert "no such task" in result["content"][0]["text"]
    assert "search" in result["content"][0]["text"]


def test_get_task_gathers_everything_and_keeps_the_newest_timeline(forge):
    out = forge.call("get_task", task="CHK-1", include_timeline=True)["structuredContent"]

    assert out["milestone"] == "Beta"
    assert out["comments"][0]["visibility"] == "internal"
    run = out["pull_requests"][0]["ci_runs"][0]
    assert (run["workflow"], run["stale"]) == ("ai_review", True)
    assert out["pull_requests"][0]["review"] is None
    assert [out["timeline"][0]["type"], out["timeline"][-1]["type"]] == ["e100", "e199"]
    assert out["timeline_truncated"]

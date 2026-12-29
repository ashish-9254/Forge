from unittest import mock

import grpc
from django.test import SimpleTestCase
from google.protobuf import empty_pb2

from identity import identity_pb2
from tests import helpers
from tracker import tracker_pb2


class ManagementTest(SimpleTestCase):
    def setUp(self):
        self.identity, self.tracker = mock.Mock(), mock.Mock()
        keys = helpers.keys()
        keys.load()
        for target, value in [("app.clients.identity", self.identity),
                              ("app.clients.tracker", self.tracker), ("app.keys.shared", keys)]:
            patcher = mock.patch(target, return_value=value)
            patcher.start()
            self.addCleanup(patcher.stop)
        self.auth = {"HTTP_AUTHORIZATION": f"Bearer {helpers.token()}"}

    def send(self, method, path, data=None):
        call = getattr(self.client, method)
        return call(path, data or {}, content_type="application/json", **self.auth)

    def test_a_new_token_is_returned_once_and_never_cached(self):
        self.identity.CreatePersonalAccessToken.return_value = identity_pb2.CreatePatResponse(
            id="p1", token="secret")
        reply = self.send("post", "/api/tokens",
                          {"name": "laptop", "scopes": ["tasks:read"], "expiresInDays": 30})
        self.assertEqual((reply.status_code, reply.json()["token"]), (201, "secret"))
        self.assertEqual(reply["Cache-Control"], "no-store")
        self.assertEqual(self.identity.CreatePersonalAccessToken.call_args.args[0].expires_in_days,
                         30)

    def test_reading_and_managing_projects_share_an_address(self):
        self.tracker.ListProjects.return_value = tracker_pb2.ListProjectsResponse()
        self.tracker.CreateProject.return_value = tracker_pb2.Project(key="NB")
        self.tracker.UpdateProject.return_value = tracker_pb2.Project(key="NB")
        self.assertEqual(self.client.get("/api/projects", **self.auth).status_code, 200)
        self.assertEqual(self.send("post", "/api/projects", {"key": "NB"}).status_code, 201)
        self.send("patch", "/api/projects/NB", {"project": "CHK", "name": "Noticeboard"})
        self.assertEqual(self.tracker.UpdateProject.call_args.args[0].project, "NB")
        self.assertEqual(self.send("delete", "/api/projects").status_code, 405)

    def test_removal_takes_the_person_and_role_from_the_address(self):
        self.tracker.RemoveProjectMember.return_value = empty_pb2.Empty()
        reply = self.send("delete", "/api/projects/NB/members/m2?role=PROJECT_ROLE_MENTOR")
        self.assertEqual(reply.status_code, 204)
        message = self.tracker.RemoveProjectMember.call_args.args[0]
        self.assertEqual((message.project, message.member_id, message.role),
                         ("NB", "m2", tracker_pb2.PROJECT_ROLE_MENTOR))

    def test_the_service_decides_who_may_manage(self):
        self.identity.SetRoles.side_effect = helpers.Refused(
            grpc.StatusCode.PERMISSION_DENIED, "admins only")
        self.assertEqual(self.send("put", "/api/members/m2/roles").status_code, 400)
        self.assertEqual(self.identity.method_calls, [])
        reply = self.send("put", "/api/members/m2/roles", {"roles": ["ROLE_ADMIN"]})
        self.assertEqual(reply.status_code, 403)
        self.assertEqual(self.identity.SetRoles.call_args.args[0].member_id, "m2")

    def test_labels_and_milestones_belong_to_the_project_in_the_address(self):
        self.tracker.CreateLabel.return_value = tracker_pb2.Label(name="api")
        self.tracker.CreateMilestone.return_value = tracker_pb2.Milestone()
        self.tracker.DeleteLabel.return_value = empty_pb2.Empty()
        self.send("post", "/api/projects/NB/labels", {"project": "CHK", "name": "api"})
        self.assertEqual(self.tracker.CreateLabel.call_args.args[0].project, "NB")
        self.send("post", "/api/projects/NB/milestones",
                  {"name": "Demo", "dueDate": {"year": 2027, "month": 1, "day": 5}})
        self.assertEqual(self.tracker.CreateMilestone.call_args.args[0].due_date.day, 5)
        self.assertEqual(self.send("delete", "/api/labels/l1").status_code, 204)

from unittest import mock

from django.test import SimpleTestCase

from app import clients


class ClientsTest(SimpleTestCase):
    def test_every_service_is_retried_soon_after_it_returns(self):
        with mock.patch("grpc.insecure_channel") as channel:
            for make in (clients.identity, clients.tracker, clients.chat):
                make.cache_clear()
                make()
                make.cache_clear()
        self.assertEqual(channel.call_count, 3)
        for call in channel.call_args_list:
            self.assertIn(("grpc.max_reconnect_backoff_ms", 3000), call.kwargs["options"])

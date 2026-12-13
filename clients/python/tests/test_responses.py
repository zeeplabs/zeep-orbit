import io
import json
import unittest
from unittest import mock
from urllib.error import HTTPError

from zeeplabs_orbit_client import ClientConfig, OrbitClient, OrbitError
from zeeplabs_orbit_client.auth import AuthClient
from zeeplabs_orbit_client.table import TableClient
from zeeplabs_orbit_client.types import AuthResponse, FileResponse, ListResponse


class _FakeClient:
    def __init__(self, response):
        self.response = response

    def _request(self, method, path, body=None, authenticated=True, **kw):
        return self.response


class _Resp:
    def __init__(self, payload, status=200):
        self._payload = json.dumps(payload).encode()
        self.status = status

    def read(self):
        return self._payload

    def __enter__(self):
        return self

    def __exit__(self, *a):
        return False


FILE = {
    "id": "f1", "name": "a.png", "size": 3, "mime_type": "image/png",
    "url": "/app/files/f1/download", "created_at": "2026-01-01T00:00:00Z",
}


class AuthResponseTest(unittest.TestCase):
    def test_login_without_user(self):
        # internal/auth/handler.go Login: {"token", "refresh_token"}
        resp = AuthClient(_FakeClient({"token": "t", "refresh_token": "r"})).login("a@b.c", "x")
        self.assertEqual(resp.token, "t")
        self.assertEqual(resp.refresh_token, "r")
        self.assertIsNone(resp.user)

    def test_register_with_token_only(self):
        # internal/auth/handler.go Register: {"token"}
        resp = AuthClient(_FakeClient({"token": "t"})).register("a@b.c", "x")
        self.assertEqual(resp.token, "t")
        self.assertIsNone(resp.refresh_token)

    def test_auth_response_ignores_unknown_fields(self):
        self.assertEqual(AuthResponse.from_dict({"token": "t", "x": 1}), AuthResponse(token="t"))


class ListAndFilesTest(unittest.TestCase):
    def test_find_many_ignores_unknown_fields(self):
        data = {"data": [{"id": 1}], "count": 1, "limit": 50, "offset": 0, "next": "x"}
        res = TableClient(_FakeClient(data), "invoices").find_many()
        self.assertEqual(res, ListResponse(data=[{"id": 1}], count=1, limit=50, offset=0))

    def test_file_response_ignores_unknown_fields(self):
        self.assertEqual(FileResponse.from_dict({**FILE, "extra": 1}), FileResponse(**FILE))

    def test_upload_returns_file_response(self):
        client = OrbitClient(ClientConfig(base_url="http://x", app="a", jwt="j"))
        with mock.patch("zeeplabs_orbit_client.client.urlopen", return_value=_Resp(FILE, 201)) as m:
            f = client.files.upload("a.png", b"abc", "image/png")
        self.assertEqual(f.id, "f1")
        req = m.call_args[0][0]
        self.assertTrue(req.get_header("Content-type").startswith("multipart/form-data; boundary="))
        self.assertEqual(req.get_header("Authorization"), "Bearer j")
        self.assertIn(b"abc", req.data)

    def test_upload_http_error_raises_orbit_error(self):
        client = OrbitClient(ClientConfig(base_url="http://x", app="a", jwt="j"))
        err = HTTPError("http://x", 400, "Bad Request", {}, io.BytesIO(b'{"error": "storage not configured for this app"}'))
        with mock.patch("zeeplabs_orbit_client.client.urlopen", side_effect=err):
            with self.assertRaises(OrbitError) as cm:
                client.files.upload("a.png", b"abc", "image/png")
        self.assertEqual(cm.exception.status, 400)
        self.assertEqual(str(cm.exception), "storage not configured for this app")


if __name__ == "__main__":
    unittest.main()

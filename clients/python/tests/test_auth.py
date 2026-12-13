import unittest

from zeeplabs_orbit_client.auth import AuthClient
from zeeplabs_orbit_client.types import AuthUser


class _FakeClient:
    def __init__(self, response):
        self.response = response
        self.calls = []

    def _request(self, method, path, body=None, authenticated=True):
        self.calls.append((method, path, body))
        return self.response


class AuthUserTest(unittest.TestCase):
    def test_me_accepts_role(self):
        fake = _FakeClient({"id": "1", "email": "a@b.c", "role": "viewer"})
        user = AuthClient(fake).me()
        self.assertEqual(user.id, "1")
        self.assertEqual(user.role, "viewer")

    def test_update_me_accepts_role(self):
        fake = _FakeClient({"id": "1", "email": "a@b.c", "name": "A", "role": "editor"})
        user = AuthClient(fake).update_me({"name": "A"})
        self.assertEqual(user.name, "A")
        self.assertEqual(user.role, "editor")
        self.assertEqual(fake.calls, [("PUT", "auth/me", {"name": "A"})])

    def test_me_accepts_the_full_server_payload(self):
        # Every key GET/PATCH/PUT /{app}/auth/me returns (internal/auth/handler.go).
        fake = _FakeClient({
            "id": "1",
            "email": "a@b.c",
            "phone": None,
            "name": "A",
            "avatar_url": None,
            "email_confirmed_at": "2026-01-01T00:00:00Z",
            "last_sign_in_at": "2026-01-02T00:00:00Z",
            "created_at": "2026-01-01T00:00:00Z",
            "updated_at": "2026-01-02T00:00:00Z",
            "role": "viewer",
        })
        user = AuthClient(fake).me()
        self.assertEqual(user.role, "viewer")
        self.assertEqual(user.created_at, "2026-01-01T00:00:00Z")
        self.assertEqual(user.last_sign_in_at, "2026-01-02T00:00:00Z")

    def test_me_ignores_unknown_fields(self):
        fake = _FakeClient({"id": "1", "email": "a@b.c", "some_future_field": True})
        user = AuthClient(fake).me()
        self.assertEqual(user.email, "a@b.c")
        self.assertIsNone(user.role)

    def test_from_dict_ignores_unknown_fields(self):
        user = AuthUser.from_dict({"id": "1", "email": "a@b.c", "role": "viewer", "x": 1})
        self.assertEqual(user, AuthUser(id="1", email="a@b.c", role="viewer"))


if __name__ == "__main__":
    unittest.main()

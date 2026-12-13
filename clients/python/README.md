# zeeplabs-orbit-client

Python client for [Zeep Orbit](https://github.com/zeeplabs/zeep-orbit) — an open-source, self-hosted platform for building apps with AI on a real backend.

```python
from zeeplabs_orbit_client import OrbitClient, ClientConfig

orbit = OrbitClient(ClientConfig(
    base_url="https://orbit.zeeplabs.com",
    app="my_app",
    jwt="your-jwt-token",
))

# CRUD
rows = orbit.table("invoices").find_many(limit=10)
invoice = orbit.table("invoices").create({"amount": 150.0, "status": "pending"})
orbit.table("invoices").delete(invoice["id"])

# Auth (login returns token and refresh_token; register returns only token)
resp = orbit.auth.login("user@example.com", "password")
print(resp.token, resp.refresh_token)

# Files
file = orbit.files.upload("photo.jpg", data, "image/jpeg")
url = orbit.files.signed_url(file.id, ttl=3600)
```

Zero external dependencies — uses only Python standard library.

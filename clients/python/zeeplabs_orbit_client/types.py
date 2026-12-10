from dataclasses import dataclass, field, fields
from typing import Any, Optional


@dataclass
class ClientConfig:
    base_url: str
    app: str
    jwt: str


@dataclass
class ListResponse:
    data: list[dict[str, Any]]
    count: int
    limit: int
    offset: int


@dataclass
class AuthResponse:
    token: str
    refresh_token: str
    user: dict[str, Any]


@dataclass
class AuthUser:
    id: str
    email: str
    name: Optional[str] = None
    phone: Optional[str] = None
    avatar_url: Optional[str] = None
    role: Optional[str] = None
    email_confirmed_at: Optional[str] = None
    last_sign_in_at: Optional[str] = None
    created_at: Optional[str] = None
    updated_at: Optional[str] = None

    @classmethod
    def from_dict(cls, data: dict[str, Any]) -> "AuthUser":
        # Ignore keys this SDK version doesn't know, so a new field on the
        # server doesn't break me()/update_me() again.
        known = {f.name for f in fields(cls)}
        return cls(**{k: v for k, v in data.items() if k in known})


@dataclass
class FileResponse:
    id: str
    name: str
    size: int
    mime_type: str
    url: str
    created_at: str

import pytest
from pymongo import MongoClient
from pymongo.read_preferences import ReadPreference

from acb_path_lo.main import (
    _mongo_history_read_preference,
    _mongo_server_selection_timeout_ms,
)


def test_mongo_history_read_preference_defaults_to_primary(monkeypatch):
    monkeypatch.delenv("MONGO_HISTORY_READ_PREFERENCE", raising=False)

    assert _mongo_history_read_preference() == ReadPreference.PRIMARY


def test_mongo_history_read_preference_can_route_reads_to_secondaries(monkeypatch):
    monkeypatch.setenv("MONGO_HISTORY_READ_PREFERENCE", "secondaryPreferred")

    client = MongoClient("mongodb://localhost:27017")
    try:
        database = client["geolocaacb"]
        history_database = database.with_options(
            read_preference=_mongo_history_read_preference()
        )

        assert database.read_preference == ReadPreference.PRIMARY
        assert history_database.read_preference == ReadPreference.SECONDARY_PREFERRED
    finally:
        client.close()


def test_mongo_history_read_preference_rejects_unknown_values(monkeypatch):
    monkeypatch.setenv("MONGO_HISTORY_READ_PREFERENCE", "secondary-preferred")

    with pytest.raises(ValueError, match="Unsupported MONGO_HISTORY_READ_PREFERENCE"):
        _mongo_history_read_preference()


def test_mongo_server_selection_timeout_is_configurable(monkeypatch):
    monkeypatch.setenv("MONGO_SERVER_SELECTION_TIMEOUT_MS", "30000")

    assert _mongo_server_selection_timeout_ms() == 30000


def test_mongo_server_selection_timeout_must_be_positive(monkeypatch):
    monkeypatch.setenv("MONGO_SERVER_SELECTION_TIMEOUT_MS", "0")

    with pytest.raises(ValueError, match="must be positive"):
        _mongo_server_selection_timeout_ms()

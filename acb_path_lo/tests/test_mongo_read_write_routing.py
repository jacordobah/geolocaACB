import unittest

from acb_path_lo.infrastructure.persistence.mongo_map_repository import (
    MongoMapRepository,
)
from acb_path_lo.infrastructure.persistence.mongo_position_repository import (
    MongoPositionRepository,
)


class Collection:
    def __init__(self, options=None):
        self.indexes = []
        self.options = options or {}

    def create_index(self, *_args, **_kwargs):
        self.indexes.append((_args, _kwargs))


class Database:
    def __init__(self):
        self.collections = {}

    def __bool__(self):
        raise NotImplementedError("Database objects have no truth value")

    def __getitem__(self, name):
        return self.get_collection(name)

    def get_collection(self, name, **_kwargs):
        return self.collections.setdefault(name, Collection(_kwargs))


class MongoReadWriteRoutingTests(unittest.TestCase):
    def test_map_repository_uses_distinct_read_and_write_databases(self):
        read_database = Database()
        write_database = Database()

        repository = MongoMapRepository(
            read_database, write_database=write_database, ensure_indexes=False
        )

        self.assertIs(repository.read_routes, read_database["routes"])
        self.assertIs(repository.routes, write_database["routes"])

    def test_map_repository_defaults_writes_to_read_database(self):
        database = Database()

        repository = MongoMapRepository(database, ensure_indexes=False)

        self.assertIs(repository.read_routes, repository.routes)

    def test_position_repository_uses_distinct_read_and_write_databases(self):
        read_database = Database()
        write_database = Database()

        repository = MongoPositionRepository(
            read_database, write_database=write_database
        )

        self.assertIs(repository.collection, read_database["gps_positions"])
        self.assertIs(repository.write_collection, write_database["gps_positions"])

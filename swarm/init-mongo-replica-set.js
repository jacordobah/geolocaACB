const config = {
  _id: "acb-geoloca-rs",
  members: [
    { _id: 0, host: "acb_mongo_db:27017", priority: 2, tags: { role: "primary" } },
    { _id: 1, host: "acb_mongo_replica_1:27017", priority: 1, tags: { role: "read1" } },
    { _id: 2, host: "acb_mongo_replica_2:27017", priority: 1, tags: { role: "read2" } },
  ],
};

try {
  const existing = rs.conf();
  const hosts = existing.members.map((member) => member.host).sort();
  const expected = config.members.map((member) => member.host).sort();
  if (existing._id !== config._id || JSON.stringify(hosts) !== JSON.stringify(expected)) {
    throw new Error("Existing replica set does not match the declared three-member topology");
  }
} catch (error) {
  if (error.code !== 94) {
    throw error;
  }
  rs.initiate(config);
}

const deadline = Date.now() + 300000;
while (Date.now() < deadline) {
  try {
    const members = rs.status().members;
    const primaries = members.filter((member) => member.stateStr === "PRIMARY");
    const secondaries = members.filter((member) => member.stateStr === "SECONDARY");
    if (members.length === 3 && primaries.length === 1 && secondaries.length === 2) {
      print("MongoDB replica set has one primary and two active secondary members");
      quit(0);
    }
  } catch (error) {
    if (error.code !== 94) {
      throw error;
    }
  }
  sleep(1000);
}

throw new Error("Timed out waiting for all MongoDB replica set members");

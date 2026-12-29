# Read a committed OpenCode snapshot without copying unrelated tables or WAL pages.
import gzip
import hashlib
import json
import pathlib
import sqlite3
import sys

path = pathlib.Path(sys.argv[1]).expanduser().resolve()
if not path.is_file():
    sys.exit(0)

detail = sys.argv[5] if sys.argv[4:5] == ["detail"] else None
known = set(json.loads(sys.argv[2]))
columns = json.loads(sys.argv[3])
db = sqlite3.connect(path.as_uri() + "?mode=ro", uri=True)
db.execute("PRAGMA query_only=ON")
db.execute("PRAGMA trusted_schema=OFF")
db.execute("BEGIN")
tables = {row[0] for row in db.execute("SELECT name FROM sqlite_master WHERE type='table'")}
groups = [group for group in (("session_v2", "session_message"), ("session", "message", "part"))
          if tables.issuperset(group)]
if not groups:
    raise ValueError("unsupported OpenCode schema")

with gzip.GzipFile(fileobj=sys.stdout.buffer, mode="wb", compresslevel=1) as out:
    def emit(row):
        out.write(json.dumps(row, separators=(",", ":"), ensure_ascii=False).encode() + b"\n")

    seen = set()
    for group in groups:
        session = group[0]
        if detail is not None:
            row = db.execute("SELECT " + columns[session] + " FROM " + session + " WHERE id=?", (detail,)).fetchone()
            if row is None:
                continue
            emit([session, *row])
            for table in group[1:]:
                sql = "SELECT " + columns[table] + " FROM " + table + " WHERE session_id=?"
                for child in db.execute(sql, (detail,)):
                    emit([table, *child])
            break
        revisions = {}
        for table in group[1:]:
            names = {row[1] for row in db.execute("PRAGMA table_info(" + table + ")")}
            if "time_updated" not in names:
                # Legacy databases have no edit clock: hash the message bodies.
                for sid, data in db.execute("SELECT session_id,data FROM " + table + " ORDER BY id"):
                    revisions.setdefault(sid, hashlib.sha256()).update(str(data).encode())
            else:
                for sid, count, stamp in db.execute("SELECT session_id,count(*),max(time_updated) FROM " + table + " GROUP BY session_id"):
                    revisions.setdefault(sid, hashlib.sha256()).update(str((table, count, stamp)).encode())
        for row in db.execute("SELECT " + columns[session] + " FROM " + session):
            sid = row[0]
            if sid in seen:
                continue
            seen.add(sid)
            digest = revisions.get(sid, hashlib.sha256())
            digest.update(str((session, row)).encode())
            version = digest.hexdigest()[:32]
            emit(["revision", sid, version])
            if version not in known or "headers" in sys.argv[4:]:
                emit([session, *row])
            if version in known:
                continue
            for table in group[1:]:
                sql = "SELECT " + columns[table] + " FROM " + table + " WHERE session_id=?"
                for child in db.execute(sql, (sid,)):
                    emit([table, *child])

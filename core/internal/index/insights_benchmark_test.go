package index

import (
	"path/filepath"
	"testing"
	"time"
)

func BenchmarkInsightsMillion(b *testing.B) {
	s, err := Open(filepath.Join(b.TempDir(), "index.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	if _, err = s.db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<1000)
 INSERT INTO sessions(session_id,host_id,agent,native_id,title,started_at,updated_at)
 SELECT 's'||i,'local','codex','s'||i,'session',1,2 FROM n;
 WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<1000)
 INSERT INTO records(record_id,session_id,host_id,seq,kind,role,content,ts)
 SELECT session_id||':'||i,session_id,'local',i,CASE WHEN i%4=0 THEN 'tool_call' WHEN i%4=1 THEN 'tool_result' ELSE 'message' END,CASE WHEN i%10=2 THEN 'user' ELSE 'assistant' END,'example body',1780000000000 FROM sessions CROSS JOIN n;`); err != nil {
		b.Fatal(err)
	}
	start := time.Now()
	if got, err := s.Insights(b.Context()); err != nil || len(got) != 1000 {
		b.Fatal(err, len(got))
	}
	b.Log("cold", time.Since(start))
	b.ResetTimer()
	for range b.N {
		if _, err := s.Insights(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
}

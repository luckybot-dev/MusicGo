package api

import (
	"testing"
)

func queueSources(t *testing.T, c *testClient, roomID string) []string {
	t.Helper()
	_, out, _ := c.do("GET", "/rooms/"+roomID+"/queue", nil)
	var ids []string
	for _, e := range out["entries"].([]any) {
		ids = append(ids, e.(map[string]any)["track"].(map[string]any)["source_id"].(string))
	}
	return ids
}

func TestQueueBatchAndDJ(t *testing.T) {
	e := newEnv(t)
	e.newUser("alice", "human")
	e.newUser("carol", "human")
	e.newUser("dj", "agent")
	alice, carol, dj := e.client("alice"), e.client("carol"), e.client("dj")
	roomID, code := alice.createRoom("房")
	carol.join(roomID, code)
	dj.join(roomID, code)
	alice.enqueue(roomID, "fake://track/now?duration=600", nil)

	add := func(id, set string) map[string]any {
		op := map[string]any{"op": "add", "url": "fake://track/" + id + "?duration=200"}
		if set != "" {
			op["set"] = set
		}
		return op
	}

	// 非 DJ 的 agent 上限 2：三首整批失败，队列不变
	sc, out, raw := dj.do("POST", "/rooms/"+roomID+"/queue/batch", map[string]any{
		"ops": []any{add("a", ""), add("b", ""), add("c", "")},
	})
	if sc != 422 || out["error"].(map[string]any)["code"] != "batch_rejected" {
		t.Fatalf("应整批拒绝: %d %s", sc, raw)
	}
	if got := queueSources(t, alice, roomID); len(got) != 0 {
		t.Fatalf("队列应不变: %v", got)
	}

	// 普通成员不能指定 DJ；房主可以
	if sc, _, _ := carol.do("POST", "/rooms/"+roomID+"/djs", map[string]any{"user_id": e.users["dj"].ID, "duration_minutes": 60}); sc != 403 {
		t.Fatalf("member 指定 DJ 应 403: %d", sc)
	}
	sc, out, raw = alice.do("POST", "/rooms/"+roomID+"/djs", map[string]any{"user_id": e.users["dj"].ID, "duration_minutes": 60})
	if sc != 200 {
		t.Fatalf("grant: %d %s", sc, raw)
	}
	snap := alice.snapshot(roomID)
	if djs := snap["djs"].([]any); len(djs) != 1 {
		t.Fatalf("快照应有 DJ: %v", snap["djs"])
	}
	version := snap["queue_version"].(string)

	// dry_run：预览但不生效
	sc, out, raw = dj.do("POST", "/rooms/"+roomID+"/queue/batch", map[string]any{
		"dry_run": true, "if_queue_version": version,
		"ops": []any{add("a", "set1"), add("b", "set1"), add("c", "set1")},
	})
	if sc != 200 || out["applied"] != false || len(out["queue"].([]any)) != 3 {
		t.Fatalf("dry_run: %d %s", sc, raw)
	}
	if got := queueSources(t, alice, roomID); len(got) != 0 {
		t.Fatalf("dry_run 不应生效: %v", got)
	}

	// 正式提交一段
	sc, out, raw = dj.do("POST", "/rooms/"+roomID+"/queue/batch", map[string]any{
		"if_queue_version": version,
		"ops":              []any{add("a", "set1"), add("b", "set1"), add("c", "set1")},
	})
	if sc != 200 || out["applied"] != true {
		t.Fatalf("batch: %d %s", sc, raw)
	}
	// carol 点歌不会插进段落
	carol.enqueue(roomID, "fake://track/x?duration=200", nil)
	want := []string{"a", "b", "c", "x"}
	if got := queueSources(t, alice, roomID); !eq(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	// 旧版本号提交被拒
	sc, out, raw = dj.do("POST", "/rooms/"+roomID+"/queue/batch", map[string]any{
		"if_queue_version": version, "ops": []any{add("d", "")},
	})
	if sc != 409 || out["error"].(map[string]any)["code"] != "stale_queue" {
		t.Fatalf("应 stale_queue: %d %s", sc, raw)
	}

	// DJ 下台
	if sc, _, raw := dj.do("DELETE", "/rooms/"+roomID+"/djs/"+e.users["dj"].ID, nil); sc != 204 {
		t.Fatalf("resign: %d %s", sc, raw)
	}
	if djs := alice.snapshot(roomID)["djs"].([]any); len(djs) != 0 {
		t.Fatal("下台后应无 DJ")
	}
}

func TestSearchBatch(t *testing.T) {
	e := newEnv(t)
	e.newUser("alice", "human")
	alice := e.client("alice")
	sc, out, raw := alice.do("POST", "/tracks/search/batch", map[string]any{
		"source": "fake", "queries": []string{"one", "two", ""}, "limit": 2,
	})
	if sc != 200 {
		t.Fatalf("%d %s", sc, raw)
	}
	res := out["results"].([]any)
	if len(res) != 3 {
		t.Fatalf("应有 3 个结果: %s", raw)
	}
	if len(res[0].(map[string]any)["tracks"].([]any)) == 0 {
		t.Fatalf("应有搜索结果: %s", raw)
	}
	if res[2].(map[string]any)["error"] == nil {
		t.Fatalf("空关键词应报错: %s", raw)
	}
}

func eq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

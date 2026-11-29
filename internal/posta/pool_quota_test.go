package posta

import (
	"context"
	"os"
	"testing"

	"posta/internal/db"
	"posta/internal/jx"
)

func TestVisiblePoolQuotaKeepsHiddenFreshRecords(t *testing.T) {
	same := func(it jx.M) bool { return jx.Str(it, "topic") == "SMM" }
	visible := func(it jx.M) bool { return !jx.Bool(it, "hidden") }
	fresh := func(it jx.M) bool { return !jx.Bool(it, "expired") }
	hidden := jx.M{"topic": "SMM", "hidden": true, "pooled_at": 10}
	shown := jx.M{"topic": "SMM", "pooled_at": 20}
	other := jx.M{"topic": "Other", "pooled_at": 1}
	pool := []jx.M{hidden, hidden, other}
	if remove, ok := poolQuotaInsertion(pool, 2, same, visible, fresh); !ok || remove != -1 {
		t.Fatal("hidden records blocked a usable candidate or were deleted")
	}
	pool = append(pool, shown, shown)
	if _, ok := poolQuotaInsertion(pool, 2, same, visible, fresh); ok {
		t.Fatal("visible target was exceeded")
	}
	if _, ok := poolQuotaInsertion([]jx.M{hidden, hidden, hidden, hidden, other}, 2, same, visible, fresh); ok {
		t.Fatal("storage reserve was unbounded")
	}
	expired := jx.Merge(hidden, jx.M{"expired": true, "pooled_at": 2})
	if remove, ok := poolQuotaInsertion([]jx.M{hidden, other, expired, shown}, 2, same, visible, fresh); !ok || remove != 2 {
		t.Fatalf("oldest expired same-profile record was not replaced: %d %t", remove, ok)
	}
}

func TestVisiblePoolQuotaPostgres(t *testing.T) {
	dsn := os.Getenv("POSTA_TEST_PG")
	if dsn == "" {
		t.Skip("POSTA_TEST_PG not set; requires disposable database")
	}
	ctx := context.Background()
	d, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	a := &App{DB: d, Mem: NewMemCache(100)}
	if err := a.LoadCatalog(ctx); err != nil {
		t.Fatal(err)
	}
	uid := randHex(16)
	u := a.User(ctx, uid, nil)
	defer d.Pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, uid)
	if err := u.SaveSettings(jx.M{"topic": "Мемы", "video_only": true, "fresh_only": false, "media_only": false, "media_no_text": false, "active_sources_only": false}); err != nil {
		t.Fatal(err)
	}
	photo := jx.M{"image": "https://example.org/p.jpg", "topic": "Мемы", "posted_at": now(), "pooled_at": now()}
	video := jx.M{"image": "https://example.org/v.jpg", "video_via": "ytdlp", "video_page": "https://www.youtube.com/watch?v=abcdefghijk", "topic": "Мемы", "posted_at": now(), "pooled_at": now()}
	other := jx.M{"image": "https://example.org/q.jpg", "topic": "Мемы ? коты", "posted_at": now(), "pooled_at": now()}
	if _, err := u.PoolUpdate(func([]jx.M) []jx.M { return []jx.M{photo, video, other} }); err != nil {
		t.Fatal(err)
	}
	if count := u.PoolTopicCount(u.SearchTopicKey()); count != 1 {
		t.Fatalf("video-only quota = %d, want 1", count)
	}
	if count, allowed, err := u.poolRefillState(u.SearchTopicKey(), 2); err != nil || count != 1 || !allowed {
		t.Fatalf("video-only refill = %d %t %v", count, allowed, err)
	}
	if shown := u.PoolForCurrentTopic(); len(shown) != 1 || !PostItemHasVideo(shown[0]) {
		t.Fatalf("video-only view = %v", shown)
	}
	u.run = &Run{}
	if u.AddItemToPoolSafely(jx.Copy(photo)) || u.run.PoolOutcomes["pool_hidden"] != 1 {
		t.Fatalf("hidden post insertion not diagnosed: %v", u.run.PoolOutcomes)
	}
	if u.AddItemToPoolSafely(jx.Copy(video)) || u.run.PoolOutcomes["pool_repeat_memory"]+u.run.PoolOutcomes["pool_known_content"]+u.run.PoolOutcomes["pool_duplicate"] != 1 {
		t.Fatalf("duplicate post insertion not diagnosed: %v", u.run.PoolOutcomes)
	}
	if u.run.PoolOutcomes["pool_saved"] != 0 {
		t.Fatalf("rejected post counted as saved: %v", u.run.PoolOutcomes)
	}
	if err := u.SaveSettings(jx.M{"video_only": false}); err != nil {
		t.Fatal(err)
	}
	if count := u.PoolTopicCount(u.SearchTopicKey()); count != 2 {
		t.Fatalf("restored quota = %d, want 2", count)
	}
	if shown := u.PoolForCurrentTopic(); len(shown) != 2 {
		t.Fatalf("restored view = %v", shown)
	}
	if len(u.Pool()) != 3 {
		t.Fatal("filtering removed stored records")
	}
	legacy := jx.M{"image": "https://example.org/legacy.jpg", "topic": "Мемы", "posted_at": now()}
	if _, err := u.PoolUpdate(func(pool []jx.M) []jx.M { return append(pool, legacy) }); err != nil {
		t.Fatal(err)
	}
	stamped, err := u.stampedPool()
	if err != nil || len(stamped) != 4 || jx.Int(PoolFindItem(stamped, ContentItemKey(legacy)), "pooled_at") <= 0 {
		t.Fatalf("legacy snapshot not stamped: %v %v", stamped, err)
	}
	if count, allowed, err := u.poolRefillStateFrom(stamped, u.SearchTopicKey(), 3); err != nil || count != 3 || allowed {
		t.Fatalf("snapshot quota = %d %t %v", count, allowed, err)
	}
	if _, err := u.PoolUpdate(func(pool []jx.M) []jx.M { return PoolWithoutImage(pool, ContentItemKey(legacy)) }); err != nil {
		t.Fatal(err)
	}
	stale := jx.Merge(photo, jx.M{"image": "https://example.org/stale.jpg", "pooled_at": now() - 8*86400})
	failed := jx.Merge(video, jx.M{"image": "https://example.org/failed.jpg", "video_page": "https://www.youtube.com/watch?v=zzzzzzzzzzz", "video_unavailable": true})
	retryable := jx.M{"image": "https://example.org/retryable.jpg", "video_via": "tgu", "video_unavailable": true, "video_page": "https://t.me/fixture/1", "topic": "Мемы", "posted_at": now(), "pooled_at": now()}
	unstamped := jx.M{"image": "https://example.org/unstamped.jpg", "topic": "Мемы", "posted_at": now()}
	if _, err := u.PoolUpdate(func(pool []jx.M) []jx.M {
		return append(pool, stale, failed, retryable, unstamped)
	}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := u.maintainedPool()
	if err != nil || len(snapshot) != 5 {
		t.Fatalf("maintained pool size=%d err=%v", len(snapshot), err)
	}
	stored := u.Pool()
	if len(stored) != len(snapshot) || PoolFindItem(stored, ContentItemKey(stale)) != nil || PoolFindItem(stored, ContentItemKey(failed)) != nil ||
		PoolFindItem(stored, ContentItemKey(other)) == nil || PoolFindItem(stored, ContentItemKey(retryable)) == nil ||
		jx.Int(PoolFindItem(stored, ContentItemKey(unstamped)), "pooled_at") <= 0 {
		t.Fatalf("maintenance removed unrelated records or did not persist stamp: %v", stored)
	}
}

func TestPoolQuotaStateCountsOnce(t *testing.T) {
	pool := []jx.M{{"topic": "a", "pooled_at": 5}, {"topic": "a", "pooled_at": 2}, {"topic": "b"}, {"topic": "a", "pooled_at": 2}}
	calls := 0
	available, remove, allowed := poolQuotaState(pool, 2, func(it jx.M) bool {
		calls++
		return jx.Str(it, "topic") == "a"
	}, func(jx.M) bool { return true }, func(it jx.M) bool { return jx.Int(it, "pooled_at") >= 5 })
	if calls != len(pool) || available != 1 || remove != 1 || !allowed {
		t.Fatalf("unexpected quota state: calls=%d available=%d remove=%d allowed=%t", calls, available, remove, allowed)
	}
}

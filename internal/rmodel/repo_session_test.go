package rmodel

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/streasure/util/uredis"
)

// testRepo 测试专用 Repo（任意前缀，键在测试内自洽）
func testRepo() *Repo {
	return NewRepo("rmodel-test")
}

// setupSessionRedis 把 "rdb" 实例注册进 uredis 全局（rmodel 固定取用，DB 14
// 与业务错开）；本机 Redis 不可用时跳过。用后 Destroy 关闭连接。
func setupSessionRedis(t *testing.T) {
	t.Helper()
	const addr = "127.0.0.1:6379"
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Skipf("local redis not available: %v", err)
	}
	_ = conn.Close()

	comp := uredis.InitRedisComponent(
		uredis.WithConfigs(map[string]uredis.URedisConfig{
			"rdb": {Network: "tcp", Address: addr, DB: 14},
		}),
		uredis.WithDialTimeout(3*time.Second),
	)
	if err := comp.Init(); err != nil {
		t.Fatalf("uredis init: %v", err)
	}
	t.Cleanup(comp.Destroy)
}

// cleanupSessionKeys 删除测试产生的三键
func cleanupSessionKeys(t *testing.T, repo *Repo, sgateID, connID, accountID, ip string) {
	t.Helper()
	rdb, err := GetRedisClient()
	if err != nil {
		return
	}
	keys := []string{repo.sessionConnKey(sgateID, connID), repo.sessionAcctKey(accountID)}
	if ip != "" {
		keys = append(keys, repo.sessionIPKey(ip))
	}
	_, _ = rdb.Del(context.Background(), keys...).Result()
}

// TestGetRepoReturnsRegisteredInstance NewRepo 构造即登记默认实例、GetRepo
// 取回同一实例——HTTP handler 跨包取用的契约（登记缺失 = 运行期 nil 解引用）。
func TestGetRepoReturnsRegisteredInstance(t *testing.T) {
	r := NewRepo("prefix-register")
	if got := GetRepo(); got != r {
		t.Fatalf("GetRepo=%p, want the instance built by NewRepo %p", got, r)
	}
}

// TestGetLastLoginServer_MissingKey 键不存在返回 ("", nil)（redis.Nil 归一，
// 不当错误上报）；空 accountID 短路同样返回空。
func TestGetLastLoginServer_MissingKey(t *testing.T) {
	setupSessionRedis(t)
	ctx := context.Background()
	repo := testRepo()
	accountID := "acct-last-missing"
	t.Cleanup(func() {
		if rdb, err := GetRedisClient(); err == nil {
			_ = rdb.Del(ctx, repo.lastLoginServerKey(accountID)).Err()
		}
	})
	if rdb, err := GetRedisClient(); err == nil {
		_ = rdb.Del(ctx, repo.lastLoginServerKey(accountID)).Err() // 确保键不存在
	}

	got, err := repo.GetLastLoginServer(ctx, accountID)
	if err != nil {
		t.Fatalf("missing key should return nil error, got %v", err)
	}
	if got != "" {
		t.Fatalf("missing key = %q, want empty", got)
	}
	if got, err := repo.GetLastLoginServer(ctx, ""); err != nil || got != "" {
		t.Fatalf("empty accountID = (%q, %v), want empty with nil error", got, err)
	}
}

// TestGetLastLoginServer_RoundTrip 写入后可读回（非 Nil 路径）。
func TestGetLastLoginServer_RoundTrip(t *testing.T) {
	setupSessionRedis(t)
	ctx := context.Background()
	repo := testRepo()
	accountID := "acct-last-round"
	serverID := "logic:zone:9"
	t.Cleanup(func() {
		if rdb, err := GetRedisClient(); err == nil {
			_ = rdb.Del(ctx, repo.lastLoginServerKey(accountID)).Err()
		}
	})

	if err := repo.SetLastLoginServer(ctx, accountID, serverID); err != nil {
		t.Fatalf("SetLastLoginServer: %v", err)
	}
	got, err := repo.GetLastLoginServer(ctx, accountID)
	if err != nil {
		t.Fatalf("GetLastLoginServer: %v", err)
	}
	if got != serverID {
		t.Fatalf("got %q, want %q", got, serverID)
	}
}

// TestWriteSession_ZSetIndex 写入即建 zset 索引：acct/ip 两键按 score 记成员，
// 踢人路由查询能解析出去重后的 sgateId。
func TestWriteSession_ZSetIndex(t *testing.T) {
	setupSessionRedis(t)
	ctx := context.Background()
	repo := testRepo()
	sgateID, connID, accountID, ip := "sg-t1", "conn-t1", "acct-t1", "192.0.2.10"
	t.Cleanup(func() { cleanupSessionKeys(t, repo, sgateID, connID, accountID, ip) })

	if err := repo.WriteSession(ctx, sgateID, connID, accountID, ip); err != nil {
		t.Fatalf("WriteSession: %v", err)
	}

	rdb, err := GetRedisClient()
	if err != nil {
		t.Fatalf("GetRedisClient: %v", err)
	}
	typ, err := rdb.Type(ctx, repo.sessionAcctKey(accountID)).Result()
	if err != nil || typ != "zset" {
		t.Fatalf("acct key type = %q err=%v, want zset", typ, err)
	}
	score, err := rdb.ZScore(ctx, repo.sessionAcctKey(accountID), sessionMember(sgateID, connID)).Result()
	if err != nil || score <= 0 {
		t.Fatalf("ZScore = %v err=%v, want >0 (login_at)", score, err)
	}

	sgates, err := repo.SessionSgatesByAccount(ctx, accountID)
	if err != nil {
		t.Fatalf("SessionSgatesByAccount: %v", err)
	}
	if len(sgates) != 1 || sgates[0] != sgateID {
		t.Fatalf("SessionSgatesByAccount = %v, want [%s]", sgates, sgateID)
	}
	sgates, err = repo.SessionSgatesByIP(ctx, ip)
	if err != nil {
		t.Fatalf("SessionSgatesByIP: %v", err)
	}
	if len(sgates) != 1 || sgates[0] != sgateID {
		t.Fatalf("SessionSgatesByIP = %v, want [%s]", sgates, sgateID)
	}
}

// TestWriteSession_DedupsAndKeepsTTL 同 sgate 多连接只解析一次（去重），
// 重复登录只更新 score 并续期，不产生新成员。
func TestWriteSession_DedupsAndKeepsTTL(t *testing.T) {
	setupSessionRedis(t)
	ctx := context.Background()
	repo := testRepo()
	sgateID, accountID, ip := "sg-t2", "acct-t2", "192.0.2.20"
	conn1, conn2 := "conn-t2a", "conn-t2b"
	t.Cleanup(func() {
		cleanupSessionKeys(t, repo, sgateID, conn1, accountID, ip)
		cleanupSessionKeys(t, repo, sgateID, conn2, accountID, ip)
	})

	if err := repo.WriteSession(ctx, sgateID, conn1, accountID, ip); err != nil {
		t.Fatalf("WriteSession conn1: %v", err)
	}
	if err := repo.WriteSession(ctx, sgateID, conn2, accountID, ip); err != nil {
		t.Fatalf("WriteSession conn2: %v", err)
	}

	sgates, err := repo.SessionSgatesByAccount(ctx, accountID)
	if err != nil {
		t.Fatalf("SessionSgatesByAccount: %v", err)
	}
	if len(sgates) != 1 || sgates[0] != sgateID {
		t.Fatalf("dedupe = %v, want [%s]", sgates, sgateID)
	}
	rdb, _ := GetRedisClient()
	ttl, err := rdb.TTL(ctx, repo.sessionAcctKey(accountID)).Result()
	if err != nil || ttl <= 0 || ttl > sessionCacheTTL {
		t.Fatalf("TTL = %v err=%v, want (0, 24h]", ttl, err)
	}
}

// TestWriteSession_TrimsStaleMembers 24h 窗口外的旧成员在下次登录时被裁掉
// （活跃索引有界的正解语义）。
func TestWriteSession_TrimsStaleMembers(t *testing.T) {
	setupSessionRedis(t)
	ctx := context.Background()
	repo := testRepo()
	sgateID, connID, accountID, ip := "sg-t3", "conn-t3", "acct-t3", "192.0.2.30"
	t.Cleanup(func() { cleanupSessionKeys(t, repo, sgateID, connID, accountID, ip) })

	rdb, err := GetRedisClient()
	if err != nil {
		t.Fatalf("GetRedisClient: %v", err)
	}
	// 预置 25h 前登录的旧成员（另一连接）
	staleMember := "sg-t3:conn-stale"
	staleScore := float64(time.Now().Add(-25 * time.Hour).Unix())
	if err := rdb.ZAdd(ctx, repo.sessionAcctKey(accountID),
		redis.Z{Score: staleScore, Member: staleMember}).Err(); err != nil {
		t.Fatalf("seed stale member: %v", err)
	}

	if err := repo.WriteSession(ctx, sgateID, connID, accountID, ip); err != nil {
		t.Fatalf("WriteSession: %v", err)
	}
	members, err := rdb.ZRange(ctx, repo.sessionAcctKey(accountID), 0, -1).Result()
	if err != nil {
		t.Fatalf("ZRange: %v", err)
	}
	if len(members) != 1 || members[0] != sessionMember(sgateID, connID) {
		t.Fatalf("members = %v, want only [%s] (stale trimmed)", members, sessionMember(sgateID, connID))
	}
}

// TestWriteSession_MigratesLegacySet 升级前的旧版 set 键：ZAdd 报 WRONGTYPE，
// 删键重写后为 zset 且新成员在位（旧条目按设计丢失，BatchValidate 兜底）。
func TestWriteSession_MigratesLegacySet(t *testing.T) {
	setupSessionRedis(t)
	ctx := context.Background()
	repo := testRepo()
	sgateID, connID, accountID, ip := "sg-t4", "conn-t4", "acct-t4", "192.0.2.40"
	t.Cleanup(func() { cleanupSessionKeys(t, repo, sgateID, connID, accountID, ip) })

	rdb, err := GetRedisClient()
	if err != nil {
		t.Fatalf("GetRedisClient: %v", err)
	}
	// 预置旧版 set 形态
	if err := rdb.SAdd(ctx, repo.sessionAcctKey(accountID), "sg-t4:conn-legacy").Err(); err != nil {
		t.Fatalf("seed legacy set: %v", err)
	}
	if err := rdb.SAdd(ctx, repo.sessionIPKey(ip), "sg-t4:conn-legacy").Err(); err != nil {
		t.Fatalf("seed legacy ip set: %v", err)
	}

	if err := repo.WriteSession(ctx, sgateID, connID, accountID, ip); err != nil {
		t.Fatalf("WriteSession should migrate legacy set: %v", err)
	}
	typ, err := rdb.Type(ctx, repo.sessionAcctKey(accountID)).Result()
	if err != nil || typ != "zset" {
		t.Fatalf("acct key type = %q err=%v, want zset after migration", typ, err)
	}
	members, err := rdb.ZRange(ctx, repo.sessionAcctKey(accountID), 0, -1).Result()
	if err != nil {
		t.Fatalf("ZRange: %v", err)
	}
	if len(members) != 1 || members[0] != sessionMember(sgateID, connID) {
		t.Fatalf("members = %v, want only new member (legacy entry dropped)", members)
	}
	typ, err = rdb.Type(ctx, repo.sessionIPKey(ip)).Result()
	if err != nil || typ != "zset" {
		t.Fatalf("ip key type = %q err=%v, want zset after migration", typ, err)
	}
}

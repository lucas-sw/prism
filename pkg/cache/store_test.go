package cache_test

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lucas-sw/prism/pkg/cache"
)

// fakeClock 让 TTL 测试可控。
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *fakeClock { return &fakeClock{t: time.Unix(1700000000, 0)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func TestSetGet(t *testing.T) {
	s := cache.New()
	if !s.Set("a", []byte("1")) {
		t.Fatal("Set 应成功")
	}
	got, ok := s.Get("a")
	if !ok || string(got) != "1" {
		t.Fatalf("Get = %q,%v", got, ok)
	}
	if _, ok := s.Get("missing"); ok {
		t.Fatal("不存在的 key 应返回 false")
	}
}

func TestGetReturnsCopy(t *testing.T) {
	s := cache.New()
	src := []byte("hello")
	s.Set("k", src)

	// 修改源切片不影响缓存
	src[0] = 'X'
	if got, _ := s.Get("k"); string(got) != "hello" {
		t.Fatalf("Set 应克隆输入，实际 %q", got)
	}

	// 修改返回切片不影响缓存
	got, _ := s.Get("k")
	got[0] = 'Y'
	if again, _ := s.Get("k"); string(again) != "hello" {
		t.Fatalf("Get 应返回副本，实际 %q", again)
	}
}

func TestStringHelpers(t *testing.T) {
	s := cache.New()
	if !s.SetString("k", "v") {
		t.Fatal("SetString 应成功")
	}
	if v, ok := s.GetString("k"); !ok || v != "v" {
		t.Fatalf("GetString = %q,%v", v, ok)
	}
}

func TestTTLExpiry(t *testing.T) {
	clk := newClock()
	s := cache.New(cache.WithClock(clk.Now))
	s.SetTTL("k", []byte("v"), 5*time.Second)

	if _, ok := s.Get("k"); !ok {
		t.Fatal("未过期时应可读")
	}
	clk.Advance(4 * time.Second)
	if _, ok := s.Get("k"); !ok {
		t.Fatal("4s 时仍应可读")
	}
	clk.Advance(2 * time.Second)
	if _, ok := s.Get("k"); ok {
		t.Fatal("过期后应不可读")
	}
}

func TestTTLZeroNeverExpires(t *testing.T) {
	clk := newClock()
	s := cache.New(cache.WithClock(clk.Now))
	s.SetTTL("k", []byte("v"), 0)
	clk.Advance(365 * 24 * time.Hour)
	if _, ok := s.Get("k"); !ok {
		t.Fatal("ttl=0 应永不过期")
	}
}

func TestDefaultTTL(t *testing.T) {
	clk := newClock()
	s := cache.New(cache.WithClock(clk.Now), cache.WithTTL(time.Second))
	s.Set("k", []byte("v"))
	clk.Advance(2 * time.Second)
	if _, ok := s.Get("k"); ok {
		t.Fatal("默认 TTL 到期后应过期")
	}
}

func TestLazyDelete(t *testing.T) {
	clk := newClock()
	s := cache.New(cache.WithClock(clk.Now))
	s.SetTTL("k", []byte("v"), time.Second)
	clk.Advance(2 * time.Second)

	// Len 不触发删除，Get 触发惰性删除
	if _, ok := s.Get("k"); ok {
		t.Fatal("应已过期")
	}
	if n := s.Len(); n != 0 {
		t.Fatalf("惰性删除后 Len 应为 0，实际 %d", n)
	}
}

func TestLazyDeleteKeepsFreshValue(t *testing.T) {
	clk := newClock()
	s := cache.New(cache.WithClock(clk.Now))
	s.SetTTL("k", []byte("old"), time.Second)
	clk.Advance(2 * time.Second)
	// 并发场景模拟：读到旧条目时它已过期，但期间被写入新值
	s.SetTTL("k", []byte("new"), time.Hour)
	if got, ok := s.Get("k"); !ok || string(got) != "new" {
		t.Fatalf("应读到新值，实际 %q,%v", got, ok)
	}
}

func TestPrune(t *testing.T) {
	clk := newClock()
	s := cache.New(cache.WithClock(clk.Now))
	for i := 0; i < 100; i++ {
		s.SetTTL(fmt.Sprintf("k%d", i), []byte("v"), time.Second)
	}
	s.SetTTL("forever", []byte("v"), 0)

	clk.Advance(2 * time.Second)
	if removed := s.Prune(); removed != 100 {
		t.Fatalf("Prune 应清理 100 条，实际 %d", removed)
	}
	if n := s.Len(); n != 1 {
		t.Fatalf("剩余应为 1 条，实际 %d", n)
	}
	if removed := s.Prune(); removed != 0 {
		t.Fatalf("二次 Prune 应清理 0 条，实际 %d", removed)
	}
}

func TestMaxEntries(t *testing.T) {
	s := cache.New(cache.WithMaxEntries(8), cache.WithShards(4)) // 每分片 2
	// 每分片最多 2 条；总量受限
	ok := 0
	for i := 0; i < 1000; i++ {
		if s.SetString(fmt.Sprintf("k%d", i), "v") {
			ok++
		}
	}
	if ok > 8 {
		t.Fatalf("写入数 %d 超过上限 8", ok)
	}
	if n := s.Len(); n > 8 {
		t.Fatalf("条目数 %d 超过上限 8", n)
	}
}

func TestMaxEntriesReclaimsExpired(t *testing.T) {
	clk := newClock()
	s := cache.New(cache.WithClock(clk.Now), cache.WithMaxEntries(1), cache.WithShards(1))
	if !s.SetString("a", "v") {
		t.Fatal("首次写入应成功")
	}
	if s.SetString("b", "v") {
		t.Fatal("满仓时应拒绝")
	}
	// 让 a 过期后再写 b，应能腾出空间
	s.SetTTL("a", []byte("v"), time.Second)
	clk.Advance(2 * time.Second)
	if !s.SetString("b", "v") {
		t.Fatal("清理过期条目后应能写入")
	}
}

func TestDeleteAndClear(t *testing.T) {
	s := cache.New()
	s.SetString("a", "1")
	s.SetString("b", "2")
	s.Delete("a")
	if _, ok := s.Get("a"); ok {
		t.Fatal("Delete 后应不存在")
	}
	if n := s.Len(); n != 1 {
		t.Fatalf("Len 应为 1，实际 %d", n)
	}
	s.Clear()
	if n := s.Len(); n != 0 {
		t.Fatalf("Clear 后 Len 应为 0，实际 %d", n)
	}
}

func TestShardsRoundUpToPowerOfTwo(t *testing.T) {
	// 无法直接观察分片数，这里验证不同分片数下读写一致
	for _, n := range []int{0, 1, 3, 7, 32, 100} {
		s := cache.New(cache.WithShards(n))
		for i := 0; i < 200; i++ {
			s.SetString(fmt.Sprintf("k%d", i), fmt.Sprintf("v%d", i))
		}
		for i := 0; i < 200; i++ {
			if v, ok := s.GetString(fmt.Sprintf("k%d", i)); !ok || v != fmt.Sprintf("v%d", i) {
				t.Fatalf("shards=%d key=%d 读写不一致", n, i)
			}
		}
	}
}

func TestConcurrentAccess(t *testing.T) {
	s := cache.New(cache.WithShards(16), cache.WithMaxEntries(2048))
	var wg sync.WaitGroup
	var ops atomic.Int64
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				k := fmt.Sprintf("k%d", (g*500+i)%512)
				switch i % 5 {
				case 0:
					s.Set(k, []byte("v"))
				case 1:
					s.Get(k)
				case 2:
					s.SetTTL(k, []byte("v"), time.Millisecond)
				case 3:
					s.Delete(k)
				case 4:
					s.GetString(k)
				}
				ops.Add(1)
			}
		}(g)
	}
	wg.Wait()
	if ops.Load() != 16*500 {
		t.Fatalf("操作数不符: %d", ops.Load())
	}
}

func TestPruneConcurrentWithSet(t *testing.T) {
	clk := newClock()
	s := cache.New(cache.WithClock(clk.Now))
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			s.SetTTL(fmt.Sprintf("k%d", i%64), []byte("v"), time.Millisecond)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			clk.Advance(time.Millisecond)
			s.Prune()
		}
	}()
	wg.Wait()
}

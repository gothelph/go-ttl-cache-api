package main

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLRUAndExpiry(t *testing.T) {
	c := newCache(2)
	now := time.Unix(100, 0)
	c.now = func() time.Time { return now }
	c.put("a", "one", time.Second)
	c.put("b", "two", 0)
	c.get("a")
	c.put("c", "three", 0)
	if _, ok := c.get("b"); ok {
		t.Fatal("least recently used key survived eviction")
	}
	now = now.Add(time.Second)
	if _, ok := c.get("a"); ok {
		t.Fatal("key is valid at its expiration time")
	}
	c.put("c", "updated", 0)
	if value, ok := c.get("c"); !ok || value != "updated" {
		t.Fatal("update failed")
	}
}

func TestHTTPValidationAndDelete(t *testing.T) {
	h := handler(newCache(2))
	cases := []struct {
		method, path, body string
		status             int
	}{
		{"PUT", "/items/a", `{"value":"hello","ttl_seconds":30}`, 200},
		{"GET", "/items/a", "", 200},
		{"PUT", "/items/b", `{"value":"x"} {}`, 400},
		{"PUT", "/items/b", `{"value":"x","ttl_seconds":-1}`, 400},
		{"PUT", "/items/b", `{"value":"x","unknown":true}`, 400},
		{"PUT", "/items/b", `null`, 400},
		{"PUT", "/items/b", `{}`, 400},
		{"POST", "/items/a", "", 405},
		{"GET", "/items/a/b", "", 404},
		{"DELETE", "/items/a", "", 204},
		{"GET", "/items/a", "", 404},
	}
	for _, tc := range cases {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
		if w.Code != tc.status {
			t.Fatalf("%s %s: got %d, want %d: %s", tc.method, tc.path, w.Code, tc.status, w.Body)
		}
	}
}

func TestConcurrentAccess(t *testing.T) {
	c := newCache(16)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			key := fmt.Sprint(i)
			for n := 0; n < 50; n++ {
				c.put(key, "value", 0)
				c.get(key)
				c.erase(key)
			}
		}(i)
	}
	wg.Wait()
	if c.order.Len() > 16 {
		t.Fatal("capacity exceeded")
	}
}

// A bounded, concurrency-safe in-memory cache exposed on loopback HTTP.
package main

import (
	"container/list"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type entry struct {
	key, value string
	expires    time.Time
}

type cache struct {
	mu       sync.Mutex
	capacity int
	order    *list.List
	items    map[string]*list.Element
	now      func() time.Time
}

func newCache(capacity int) *cache {
	return &cache{capacity: capacity, order: list.New(), items: make(map[string]*list.Element), now: time.Now}
}

func (c *cache) remove(element *list.Element) {
	delete(c.items, element.Value.(entry).key)
	c.order.Remove(element)
}

func expired(item entry, now time.Time) bool {
	return !item.expires.IsZero() && !now.Before(item.expires)
}

func (c *cache) put(key, value string, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for _, element := range c.items {
		if expired(element.Value.(entry), now) {
			c.remove(element)
		}
	}
	item := entry{key: key, value: value}
	if ttl > 0 {
		item.expires = now.Add(ttl)
	}
	if element, ok := c.items[key]; ok {
		element.Value = item
		c.order.MoveToFront(element)
		return
	}
	c.items[key] = c.order.PushFront(item)
	if c.order.Len() > c.capacity {
		c.remove(c.order.Back())
	}
}

func (c *cache) get(key string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	element, ok := c.items[key]
	if !ok {
		return "", false
	}
	item := element.Value.(entry)
	if expired(item, c.now()) {
		c.remove(element)
		return "", false
	}
	c.order.MoveToFront(element)
	return item.value, true
}

func (c *cache) erase(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	element, ok := c.items[key]
	if !ok {
		return false
	}
	valid := !expired(element.Value.(entry), c.now())
	c.remove(element)
	return valid
}

var keyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func reply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func handler(c *cache) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/items/")
		if !strings.HasPrefix(r.URL.Path, "/items/") || !keyPattern.MatchString(key) {
			reply(w, 404, map[string]string{"error": "use /items/KEY; key: letters, digits, underscore or hyphen, 1..64 characters"})
			return
		}
		switch r.Method {
		case http.MethodGet:
			value, ok := c.get(key)
			if !ok {
				reply(w, 404, map[string]string{"error": "not found or expired"})
				return
			}
			reply(w, 200, map[string]string{"key": key, "value": value})
		case http.MethodPut:
			var body struct {
				Value      *string `json:"value"`
				TTLSeconds int64   `json:"ttl_seconds"`
			}
			decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024))
			decoder.DisallowUnknownFields()
			err := decoder.Decode(&body)
			if err != nil || body.Value == nil || len(*body.Value) > 8192 || body.TTLSeconds < 0 || body.TTLSeconds > 86400 {
				reply(w, 400, map[string]string{"error": "expected JSON with value string (at most 8192 bytes) and optional ttl_seconds 0..86400"})
				return
			}
			if decoder.Decode(new(any)) != io.EOF {
				reply(w, 400, map[string]string{"error": "expected exactly one JSON object"})
				return
			}
			c.put(key, *body.Value, time.Duration(body.TTLSeconds)*time.Second)
			reply(w, 200, map[string]string{"key": key, "value": *body.Value})
		case http.MethodDelete:
			if !c.erase(key) {
				reply(w, 404, map[string]string{"error": "not found or expired"})
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Allow", "GET, PUT, DELETE")
			reply(w, 405, map[string]string{"error": "method not allowed"})
		}
	})
}

func main() {
	address := flag.String("addr", "127.0.0.1:8080", "loopback IP and port")
	capacity := flag.Int("capacity", 256, "maximum entries, 1..10000")
	flag.Parse()
	host, port, err := net.SplitHostPort(*address)
	ip := net.ParseIP(host)
	portNumber, portErr := strconv.Atoi(port)
	if err != nil || portErr != nil || ip == nil || !ip.IsLoopback() || portNumber < 1 || portNumber > 65535 || *capacity < 1 || *capacity > 10000 || flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "Use a loopback IP:port and capacity 1..10000.")
		os.Exit(1)
	}
	server := &http.Server{Addr: *address, Handler: handler(newCache(*capacity)), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 64 * 1024}
	fmt.Println("Cache API listening on http://" + *address)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

package lru

import "testing"

// TestEvictOldest checks that a full cache removes the least recently
// used value, and that Get makes a value recent.
func TestEvictOldest(t *testing.T) {
	c := New[string, int](2)
	c.Put("a", 1)
	c.Put("b", 2)
	if _, ok := c.Get("a"); !ok { // "a" is now the most recent
		t.Fatal("a is missing")
	}
	c.Put("c", 3) // removes "b"
	if _, ok := c.Get("b"); ok {
		t.Error("b is still in the cache")
	}
	if v, _ := c.Get("a"); v != 1 {
		t.Errorf("a = %d, want 1", v)
	}
	if c.Len() != 2 {
		t.Errorf("Len = %d, want 2", c.Len())
	}
}

// TestReplace checks that Put on a known key changes the value and
// does not grow the cache.
func TestReplace(t *testing.T) {
	c := New[string, int](0) // less than 1 is 1
	c.Put("a", 1)
	c.Put("a", 2)
	if v, _ := c.Get("a"); v != 2 || c.Len() != 1 {
		t.Errorf("a = %d, Len = %d; want 2, 1", v, c.Len())
	}
}

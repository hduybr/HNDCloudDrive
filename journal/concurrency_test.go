package journal

import (
	"context"
	"sync"
	"testing"
)

func TestConcurrentFlushSerializesWorkers(t *testing.T) {
	q := open(t, t.TempDir())
	r := mock()
	stage(t, q, "a", "", "one")
	stage(t, q, "b", "", "two")
	var wg sync.WaitGroup
	wg.Add(2)
	for i := 0; i < 2; i++ {
		go func() {
			defer wg.Done()
			ok, e := q.FlushOne(context.Background(), r)
			if e != nil || !ok {
				t.Errorf("flush %v %v", ok, e)
			}
		}()
	}
	wg.Wait()
	count(t, q, 0)
	if r.files["a"] != "one" || r.files["b"] != "two" {
		t.Fatal("lost writes")
	}
}

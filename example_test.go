// Package arena_test contains example functions that appear in pkg.go.dev
// documentation as runnable, verifiable code snippets.
package arena_test

import (
	"fmt"

	arena "github.com/VoolFI71/go-arena"
)

// ExampleNew demonstrates allocating a struct inside an arena and reading it
// back. The struct lives in arena memory — zero heap allocations, zero GC load.
func ExampleNew() {
	type User struct {
		ID   int
		Name string
	}

	mem := arena.NewArena(4096, 0)

	u := arena.New[User](mem)
	u.ID = 1
	u.Name = mem.AllocString("Alice")

	fmt.Println(u.ID, u.Name)
	// Output:
	// 1 Alice
}

// ExampleArena_Reset shows the typical request-scoped pattern: allocate freely,
// then wipe everything in O(1) with Reset — no GC involved.
func ExampleArena_Reset() {
	mem := arena.NewArena(4096, 0)

	for i := 0; i < 3; i++ {
		p := arena.New[int](mem)
		*p = i * 10
		// ... use p within this iteration ...
		mem.Reset() // cursor → 0, chunks retained, O(1)
	}

	fmt.Println("done")
	// Output:
	// done
}

// ExampleMakeSlice shows creating a typed slice inside the arena.
func ExampleMakeSlice() {
	mem := arena.NewArena(4096, 0)

	items := arena.MakeSlice[int](mem, 0, 8)
	items = arena.Append(mem, items, 10, 20, 30)

	fmt.Println(items)
	// Output:
	// [10 20 30]
}

// ExampleArenaPool demonstrates the recommended HTTP-server pattern:
// one global pool, Get/Put per request, zero heap allocations inside.
func ExampleArenaPool() {
	type Request struct {
		Body string
	}

	pool := arena.NewArenaPool(64*1024, 0) // 64 KB per arena

	handleRequest := func(rawBody []byte) string {
		mem := pool.Get()
		defer pool.Put(mem)

		req := arena.New[Request](mem)
		req.Body = mem.AllocBytesToString(rawBody)
		return req.Body
	}

	result := handleRequest([]byte("hello"))
	fmt.Println(result)
	// Output:
	// hello
}

// ExampleNewArenaOffHeap shows how to create a GC-invisible arena backed
// directly by OS memory (VirtualAlloc on Windows, mmap on Unix).
func ExampleNewArenaOffHeap() {
	mem, err := arena.NewArenaOffHeap(4096, 0)
	if err != nil {
		panic(err)
	}
	defer mem.Close() // must call — releases OS memory

	p := arena.New[int](mem)
	*p = 42
	fmt.Println(*p)
	// Output:
	// 42
}

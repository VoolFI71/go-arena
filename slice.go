package arena

import (
	"math"
	"unsafe"
)

// MakeSlice creates a slice in the arena with given length and capacity. / MakeSlice создает слайс в арене с заданной длиной и емкостью.
func MakeSlice[T any](a *Arena, length int, capacity int) []T {
	if length < 0 || capacity < 0 {
		panic("slice length and capacity must be non-negative")
	}
	if capacity < length {
		panic("cap must be >= len")
	}
	if capacity == 0 {
		return nil
	}

	elemSize := int(unsafe.Sizeof(*new(T)))
	elemAlign := int(unsafe.Alignof(*new(T)))
	if elemSize == 0 {
		return make([]T, length, capacity)
	}

	total := elemSize * capacity
	if total/elemSize != capacity {
		panic("slice size overflow")
	}

	ptr := a.allocRaw(total, elemAlign)
	return unsafe.Slice((*T)(ptr), capacity)[:length]
}

// Append adds items, allocating inside arena when cap is insufficient. / Append добавляет элементы в слайс, выделяя память в арене при нехватке cap.
func Append[T any](a *Arena, slice []T, items ...T) []T {
	if len(items) == 0 {
		return slice
	}
	if len(items) > math.MaxInt-len(slice) {
		panic("arena: slice capacity overflow")
	}
	needed := len(slice) + len(items)
	if needed <= cap(slice) {
		return append(slice, items...)
	}

	newCap := needed
	if cap(slice) <= math.MaxInt/2 {
		doubled := cap(slice) * 2
		if doubled > newCap {
			newCap = doubled
		}
	}

	newSlice := MakeSlice[T](a, len(slice), newCap)
	copy(newSlice, slice)
	newSlice = append(newSlice, items...)
	return newSlice
}

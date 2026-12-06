package util

import (
	"reflect"
	"sync"
)

// DeepCopy returns a deep copy of v, like copying a C++ value: slices (std::vector), pointers
// (std::optional) and maps are duplicated. The generated packets have only exported fields; an
// unexported field is copied shallowly.
func DeepCopy[T any](v T) T {
	var out T
	deepCopyValue(reflect.ValueOf(&out).Elem(), reflect.ValueOf(&v).Elem())
	return out
}

func deepCopyValue(dst, src reflect.Value) {
	switch src.Kind() {
	case reflect.Pointer:
		if src.IsNil() {
			dst.SetZero()
			return
		}
		p := reflect.New(src.Type().Elem())
		deepCopyValue(p.Elem(), src.Elem())
		dst.Set(p)
	case reflect.Slice:
		if src.IsNil() {
			dst.SetZero()
			return
		}
		s := reflect.MakeSlice(src.Type(), src.Len(), src.Len())
		if needsDeepCopy(src.Type().Elem()) {
			for i := 0; i < src.Len(); i++ {
				deepCopyValue(s.Index(i), src.Index(i))
			}
		} else {
			reflect.Copy(s, src)
		}
		dst.Set(s)
	case reflect.Array:
		for i := 0; i < src.Len(); i++ {
			deepCopyValue(dst.Index(i), src.Index(i))
		}
	case reflect.Map:
		if src.IsNil() {
			dst.SetZero()
			return
		}
		m := reflect.MakeMapWithSize(src.Type(), src.Len())
		it := src.MapRange()
		for it.Next() {
			v := reflect.New(src.Type().Elem()).Elem()
			deepCopyValue(v, it.Value())
			m.SetMapIndex(it.Key(), v)
		}
		dst.Set(m)
	case reflect.Struct:
		dst.Set(src)
		if !needsDeepCopy(src.Type()) {
			return
		}
		for i := 0; i < src.NumField(); i++ {
			if f := dst.Field(i); f.CanSet() {
				deepCopyValue(f, src.Field(i))
			}
		}
	default:
		dst.Set(src)
	}
}

// deepTypes caches needsDeepCopy per type.
var deepTypes sync.Map // reflect.Type -> bool

// needsDeepCopy tells whether a type contains shared data (pointer, slice, map…).
func needsDeepCopy(t reflect.Type) bool {
	if v, ok := deepTypes.Load(t); ok {
		return v.(bool)
	}
	r := computeNeedsDeepCopy(t)
	deepTypes.Store(t, r)
	return r
}

func computeNeedsDeepCopy(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Map, reflect.Interface, reflect.Chan, reflect.Func:
		return true
	case reflect.Array:
		return needsDeepCopy(t.Elem())
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			if needsDeepCopy(t.Field(i).Type) {
				return true
			}
		}
	}
	return false
}

package http

import "reflect"

// Only copy branches with nil lists. Published snapshots can be shared by other
// readers. Never edit them or reinterpret raw JSON, binary data or nullable pointers.
func wireLists[T any](value T) T {
	if v := withLists(reflect.ValueOf(value)); v.IsValid() {
		return v.Interface().(T)
	}
	return value
}

func withLists(v reflect.Value) reflect.Value {
	var out reflect.Value
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			if item := withLists(v.Elem()); item.IsValid() {
				if v.Kind() == reflect.Interface {
					return item
				}
				out = reflect.New(v.Type().Elem())
				out.Elem().Set(item)
			}
		}
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			break
		}
		if v.IsNil() {
			return reflect.MakeSlice(v.Type(), 0, 0)
		}
		for i := 0; i < v.Len(); i++ {
			if item := withLists(v.Index(i)); item.IsValid() {
				if !out.IsValid() {
					out = reflect.MakeSlice(v.Type(), v.Len(), v.Len())
					reflect.Copy(out, v)
				}
				out.Index(i).Set(item)
			}
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			field := v.Field(i)
			if !field.CanInterface() {
				continue
			}
			switch field.Kind() {
			case reflect.Slice, reflect.Struct, reflect.Map, reflect.Pointer, reflect.Interface:
			default:
				continue
			}
			tags := v.Type().Field(i).Tag
			if tags.Get("json") == "-" || tags.Get("wire") == "nullable" {
				continue
			}
			if item := withLists(field); item.IsValid() {
				if !out.IsValid() {
					out = reflect.New(v.Type()).Elem()
					out.Set(v)
				}
				out.Field(i).Set(item)
			}
		}
	case reflect.Map:
		it := v.MapRange()
		for it.Next() {
			if item := withLists(it.Value()); item.IsValid() {
				if !out.IsValid() {
					out = reflect.MakeMapWithSize(v.Type(), v.Len())
					all := v.MapRange()
					for all.Next() {
						out.SetMapIndex(all.Key(), all.Value())
					}
				}
				out.SetMapIndex(it.Key(), item)
			}
		}
	}
	return out
}

// Package tool owns ordered, named registration independent of product tools.
package tool

// Index is assembled before execution and immutable after publication.
// E is the consumer's typed descriptor; its fields are opaque to the registry.
type Index[E any] struct {
	entries map[string]E
	order   []string
}

func New[E any]() *Index[E] { return &Index[E]{entries: make(map[string]E)} }
func (r *Index[E]) Set(name string, e E) {
	if _, exists := r.entries[name]; !exists {
		r.order = append(r.order, name)
	}
	r.entries[name] = e
}
func (r *Index[E]) Lookup(name string) (E, bool) { e, ok := r.entries[name]; return e, ok }
func (r *Index[E]) Get(name string) E            { return r.entries[name] }
func (r *Index[E]) Names() []string              { return append([]string(nil), r.order...) }
func (r *Index[E]) Len() int                     { return len(r.order) }

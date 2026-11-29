// Package types contains cross-module generic types.
//
// It must not import business modules or openapi packages.
package types

const (
	// DefaultPage is the default page number for list requests.
	DefaultPage = 1
	// DefaultPageSize is the default page size for list requests.
	DefaultPageSize = 20
	// MaxPageSize is the maximum accepted page size.
	MaxPageSize = 100
)

// Pagination is the shared page/page_size request contract.
type Pagination struct {
	Page     int `json:"page"`
	PageSize int `json:"page_size"`
}

// Normalize applies defaults and the page size cap.
func (p Pagination) Normalize() Pagination {
	if p.Page <= 0 {
		p.Page = DefaultPage
	}
	if p.PageSize <= 0 {
		p.PageSize = DefaultPageSize
	}
	if p.PageSize > MaxPageSize {
		p.PageSize = MaxPageSize
	}
	return p
}

// Offset returns the zero-based result offset.
func (p Pagination) Offset() int {
	p = p.Normalize()
	return (p.Page - 1) * p.PageSize
}

// Page is the shared list response envelope.
type Page[T any] struct {
	Data     []T `json:"data"`
	Total    int `json:"total"`
	Page     int `json:"page"`
	PageSize int `json:"page_size"`
}

// NewPage builds a normalized page response.
func NewPage[T any](items []T, total, page, pageSize int) Page[T] {
	p := Pagination{Page: page, PageSize: pageSize}.Normalize()
	if items == nil {
		items = []T{}
	}
	return Page[T]{Data: items, Total: total, Page: p.Page, PageSize: p.PageSize}
}

// EmptyPage returns an empty normalized page response.
func EmptyPage[T any](page, pageSize int) Page[T] {
	return NewPage([]T{}, 0, page, pageSize)
}

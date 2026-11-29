package types_test

import (
	"encoding/json"
	"testing"

	"github.com/yaoapp/yao/modules/types"
)

func TestPaginationNormalize(t *testing.T) {
	cases := []struct {
		name string
		in   types.Pagination
		want types.Pagination
	}{
		{"defaults", types.Pagination{}, types.Pagination{Page: 1, PageSize: 20}},
		{"negative", types.Pagination{Page: -1, PageSize: -1}, types.Pagination{Page: 1, PageSize: 20}},
		{"cap", types.Pagination{Page: 2, PageSize: 1000}, types.Pagination{Page: 2, PageSize: 100}},
		{"valid", types.Pagination{Page: 3, PageSize: 10}, types.Pagination{Page: 3, PageSize: 10}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.in.Normalize(); got != tc.want {
				t.Fatalf("Normalize()=%+v want %+v", got, tc.want)
			}
		})
	}
	if got := (types.Pagination{Page: 3, PageSize: 10}).Offset(); got != 20 {
		t.Fatalf("Offset()=%d want 20", got)
	}
}

func TestPageJSONContract(t *testing.T) {
	page := types.NewPage([]string{"a", "b"}, 5, 2, 2)
	raw, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got["total"].(float64) != 5 || got["page"].(float64) != 2 || got["page_size"].(float64) != 2 {
		t.Fatalf("unexpected JSON: %s", raw)
	}
	if len(got["data"].([]any)) != 2 {
		t.Fatalf("unexpected data: %s", raw)
	}
}

func TestEmptyPage(t *testing.T) {
	page := types.EmptyPage[string](0, 500)
	if page.Data == nil || len(page.Data) != 0 {
		t.Fatalf("empty page data must be an empty non-nil slice: %#v", page.Data)
	}
	if page.Page != 1 || page.PageSize != 100 {
		t.Fatalf("normalization mismatch: %+v", page)
	}
}

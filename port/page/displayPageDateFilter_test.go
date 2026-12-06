package page

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/port-labs/terraform-provider-port-labs/v2/internal/cli"
)

func TestPageToPortBodyDisplayPageDateFilter(t *testing.T) {
	t.Run("sends displayPageDateFilter when configured", func(t *testing.T) {
		body, err := PageToPortBody(&PageModel{
			Identifier:              types.StringValue("dashboard"),
			Type:                    types.StringValue("dashboard"),
			DisplayPageDateFilter:   types.BoolValue(false),
		})
		if err != nil {
			t.Fatal(err)
		}
		if body.DisplayPageDateFilter == nil || *body.DisplayPageDateFilter != false {
			t.Fatalf("expected displayPageDateFilter false, got %v", body.DisplayPageDateFilter)
		}
	})

	t.Run("omits displayPageDateFilter when it is not configured", func(t *testing.T) {
		body, err := PageToPortBody(&PageModel{
			Identifier:            types.StringValue("dashboard"),
			Type:                  types.StringValue("dashboard"),
			DisplayPageDateFilter: types.BoolNull(),
		})
		if err != nil {
			t.Fatal(err)
		}
		if body.DisplayPageDateFilter != nil {
			t.Fatalf("expected displayPageDateFilter to be omitted, got %v", *body.DisplayPageDateFilter)
		}
	})
}

func TestRefreshPageToStateDisplayPageDateFilter(t *testing.T) {
	r := &PageResource{portClient: &cli.PortClient{}}

	t.Run("maps API value to state", func(t *testing.T) {
		display := false
		model := &PageModel{}
		if err := r.refreshPageToState(model, &cli.Page{
			Identifier:            "dashboard",
			Type:                  "dashboard",
			DisplayPageDateFilter: &display,
		}); err != nil {
			t.Fatal(err)
		}
		if model.DisplayPageDateFilter.IsNull() || !model.DisplayPageDateFilter.Equal(types.BoolValue(false)) {
			t.Fatalf("unexpected state: %v", model.DisplayPageDateFilter)
		}
	})

	t.Run("is null when the API omits the field", func(t *testing.T) {
		model := &PageModel{DisplayPageDateFilter: types.BoolValue(false)}
		if err := r.refreshPageToState(model, &cli.Page{Identifier: "dashboard", Type: "dashboard"}); err != nil {
			t.Fatal(err)
		}
		if !model.DisplayPageDateFilter.IsNull() {
			t.Fatalf("expected null, got %v", model.DisplayPageDateFilter)
		}
	})
}
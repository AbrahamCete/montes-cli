package iepnb

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// TestLive checks the real service. It only requests small attribute pages.
func TestLive(t *testing.T) {
	if os.Getenv("MONTES_LIVE") != "1" {
		t.Skip("set MONTES_LIVE=1 to query iepnb.gob.es")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	c := NewClient()
	two := Page{Limit: 2}

	t.Run("forests", func(t *testing.T) {
		accented, err := c.Forests(ctx, ForestQuery{Page: two, Owner: "Rascafría", Province: "Madrid", PublicUtility: true})
		if err != nil {
			t.Fatal(err)
		}
		plain, err := c.Forests(ctx, ForestQuery{Page: two, Owner: "rascafria", Province: "28", PublicUtility: true})
		if err != nil {
			t.Fatal(err)
		}
		if *accented.NumberMatched == 0 || *accented.NumberMatched != *plain.NumberMatched {
			t.Errorf("accent folding differs: %d and %d", *accented.NumberMatched, *plain.NumberMatched)
		}
		first := accented.Records[0]
		if first.PublicUtility == nil || !*first.PublicUtility || !strings.Contains(first.Owner, "RASCAFR") {
			t.Errorf("record = %+v", first)
		}
		byCode, err := c.Forests(ctx, ForestQuery{Page: Page{Code: first.Code}})
		if err != nil || byCode.Records[0].PropertyID != first.PropertyID {
			t.Errorf("code lookup = %+v, %v", byCode, err)
		}
	})
	t.Run("forests near a point", func(t *testing.T) {
		res, err := c.Forests(ctx, ForestQuery{Page: Page{Limit: 2, Near: &Near{Lat: 40.8, Lon: -4, RadiusM: 5000}}})
		if err != nil || *res.NumberMatched == 0 {
			t.Fatalf("res = %+v, err = %v", res, err)
		}
	})
	t.Run("vias in a municipality stored without its zero", func(t *testing.T) {
		res, err := c.Vias(ctx, ViaQuery{Page: two, Municipality: "04091", Type: "canada"})
		if err != nil || *res.NumberMatched == 0 || res.Records[0].MunicipalityCode != "04091" {
			t.Fatalf("res = %+v, err = %v", res, err)
		}
	})
	t.Run("every via type and status exists", func(t *testing.T) {
		for _, v := range ViaTypeValues() {
			if res, err := c.Vias(ctx, ViaQuery{Page: Page{Limit: 1}, Type: v}); err != nil || *res.NumberMatched == 0 {
				t.Errorf("type %s: %v", v, err)
			}
		}
		for _, v := range ViaStatusValues() {
			if res, err := c.Vias(ctx, ViaQuery{Page: Page{Limit: 1}, Status: v}); err != nil || *res.NumberMatched == 0 {
				t.Errorf("status %s: %v", v, err)
			}
		}
	})
	t.Run("wetlands", func(t *testing.T) {
		res, err := c.Wetlands(ctx, WetlandQuery{Page: two, Region: "Andalucía", Name: "dulce"})
		if err != nil || *res.NumberMatched == 0 || res.Records[0].AreaHa == nil {
			t.Fatalf("res = %+v, err = %v", res, err)
		}
	})
	t.Run("designations", func(t *testing.T) {
		quoted, err := c.Designations(ctx, DesignationQuery{Page: two, Type: "ramsar", Name: "L'Albufera"})
		if err != nil || *quoted.NumberMatched != 1 {
			t.Fatalf("quoted name: %+v, %v", quoted, err)
		}
		sum := 0
		for _, kind := range DesignationTypeValues() {
			res, err := c.Designations(ctx, DesignationQuery{Page: Page{Limit: 1}, Type: kind})
			if err != nil || res.NumberReturned != 1 {
				t.Fatalf("%s: %+v, %v", kind, res, err)
			}
			sum += *res.NumberMatched
		}
		all, err := c.Designations(ctx, DesignationQuery{Page: Page{Limit: 1, Offset: sum - 1}})
		if err != nil || *all.NumberMatched != sum || all.NumberReturned != 1 || all.Records[0].Type != "geopark" || *all.Truncated {
			t.Fatalf("combined paging: %+v, %v", all, err)
		}
	})
	t.Run("inventory", func(t *testing.T) {
		res, err := c.Inventory(ctx, InventoryQuery{Page: two, Province: "Madrid", Species: "21"})
		if err != nil || *res.NumberMatched == 0 {
			t.Fatalf("res = %+v, err = %v", res, err)
		}
		p := res.Records[0]
		if p.Lat == nil || *p.Lat < 40 || *p.Lat > 42 || p.BiomassTHa == nil {
			t.Errorf("plot = %+v", p)
		}
		if one, err := c.Inventory(ctx, InventoryQuery{Page: Page{Code: p.Code}}); err != nil || *one.NumberMatched != 1 {
			t.Errorf("plot code %s is not unique: %v", p.Code, err)
		}
	})
}

package iepnb

import (
	"fmt"
	"strings"
)

// Every CQL fragment is built here from fixed attribute names and validated values.

func cqlQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func cqlEquals(attr, value string) string { return attr + "=" + cqlQuote(value) }

// cqlContains matches text ignoring case and accents. Upstream names are written with and
// without accents, and a plain ILIKE would report false zero-result searches.
func cqlContains(attr, text string) string {
	return fmt.Sprintf("strStripAccents(%s) ILIKE %s", attr, cqlQuote("%"+stripAccents(text)+"%"))
}

func cqlAny(terms ...string) string {
	if len(terms) == 1 {
		return terms[0]
	}
	return "(" + strings.Join(terms, " OR ") + ")"
}

// cqlListHas matches one exact item of a comma-separated list attribute.
func cqlListHas(attr, item string) string {
	return cqlAny(
		cqlEquals(attr, item),
		attr+" LIKE "+cqlQuote(item+",%"),
		attr+" LIKE "+cqlQuote("%,"+item),
		attr+" LIKE "+cqlQuote("%,"+item+",%"),
	)
}

func cqlBBox(n Near) string {
	b := boundingBox(n)
	return fmt.Sprintf("BBOX(geom,%s,%s,%s,%s,'CRS:84')", formatE7(b[0]), formatE7(b[1]), formatE7(b[2]), formatE7(b[3]))
}

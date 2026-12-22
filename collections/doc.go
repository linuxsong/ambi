// Package collections provides optional incremental collection projections
// over core.ListSource without copy-on-write state or reflection.
//
// FilterList and SortList each implement core.ListSource and maintain dual
// order-statistic red-black trees paired with a private splice ring log,
// enabling composable pipelines such as List -> FilterList -> SortList.
package collections

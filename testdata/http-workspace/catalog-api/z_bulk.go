package main

import "net/http"

// registerBulk mounts 20 routes that share the segment "bulk". A caller whose path has that
// literal ranks all of them ahead of GET /items/{id}, so its shortlist of 20 does not hold that
// route (spec 010). The file sorts last by id so every other caller's shortlist is unchanged.
func registerBulk(mux *http.ServeMux) {
	mux.HandleFunc("GET /bulk/{id}/n01", bulkItem)
	mux.HandleFunc("GET /bulk/{id}/n02", bulkItem)
	mux.HandleFunc("GET /bulk/{id}/n03", bulkItem)
	mux.HandleFunc("GET /bulk/{id}/n04", bulkItem)
	mux.HandleFunc("GET /bulk/{id}/n05", bulkItem)
	mux.HandleFunc("GET /bulk/{id}/n06", bulkItem)
	mux.HandleFunc("GET /bulk/{id}/n07", bulkItem)
	mux.HandleFunc("GET /bulk/{id}/n08", bulkItem)
	mux.HandleFunc("GET /bulk/{id}/n09", bulkItem)
	mux.HandleFunc("GET /bulk/{id}/n10", bulkItem)
	mux.HandleFunc("GET /bulk/{id}/n11", bulkItem)
	mux.HandleFunc("GET /bulk/{id}/n12", bulkItem)
	mux.HandleFunc("GET /bulk/{id}/n13", bulkItem)
	mux.HandleFunc("GET /bulk/{id}/n14", bulkItem)
	mux.HandleFunc("GET /bulk/{id}/n15", bulkItem)
	mux.HandleFunc("GET /bulk/{id}/n16", bulkItem)
	mux.HandleFunc("GET /bulk/{id}/n17", bulkItem)
	mux.HandleFunc("GET /bulk/{id}/n18", bulkItem)
	mux.HandleFunc("GET /bulk/{id}/n19", bulkItem)
	mux.HandleFunc("GET /bulk/{id}/n20", bulkItem)
}

func bulkItem(w http.ResponseWriter, r *http.Request) {
	w.Write([]byte(`{}`))
}

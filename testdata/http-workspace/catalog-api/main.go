package main

import (
	"log"
	"net/http"
)

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /items/{id}", getItem)
	mux.HandleFunc("GET /items/{id}/reviews", listReviews)
	mux.Handle("/admin/", http.StripPrefix("/admin", adminMux()))

	log.Fatal(http.ListenAndServe(":8080", mux))
}

package main

import (
	"fmt"
	"net/http"
)

func getItem(w http.ResponseWriter, r *http.Request) {
	fmt.Fprintf(w, `{"id": %q}`, r.PathValue("id"))
}

func listReviews(w http.ResponseWriter, r *http.Request) {
	fmt.Fprintf(w, `{"item": %q, "reviews": []}`, r.PathValue("id"))
}

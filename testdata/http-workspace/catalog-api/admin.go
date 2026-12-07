package main

import "net/http"

// adminMux is mounted under /admin in main.go, so its routes are reached as /admin/...
func adminMux() *http.ServeMux {
	admin := http.NewServeMux()
	admin.HandleFunc("GET /stats", itemStats)
	return admin
}

func itemStats(w http.ResponseWriter, r *http.Request) {
	w.Write([]byte(`{"items": 0}`))
}

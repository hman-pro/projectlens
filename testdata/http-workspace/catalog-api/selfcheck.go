package main

import "net/http"

// selfCheck calls this service's own item route by its host name, as a smoke probe.
func selfCheck() error {
	resp, err := http.Get("http://catalog-api:8080/items/1")
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

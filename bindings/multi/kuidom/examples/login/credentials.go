package main

import "log"

// credentials is what the page sends to the server to sign up or log in.
type credentials struct {
	Username, Password string
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

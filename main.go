package main

import (
	laravel "go.laravel.com"

	"relay/bootstrap"
)

func main() {
	laravel.Run(bootstrap.Options())
}

package main

import (
	"github.com/DonaldMurillo/gofastr-plugins/spa/example/internal/demo"
	"github.com/DonaldMurillo/gofastr/core/middleware"
	"github.com/DonaldMurillo/gofastr/framework"
)

func main() {
	// Solid's DOM runtime assigns its compiled HTML templates as strings.
	demo.Run(framework.WithSecurityHeaders(middleware.SecurityHeadersConfig{NoTrustedTypes: true}))
}

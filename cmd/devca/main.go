package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/vrundupadhyay/payments/internal/platform/mtls"
)

func main() {
	outDir := flag.String("out", "certs", "output directory for ECDSA CA and service certs")
	flag.Parse()

	if err := mtls.GenerateDevCA(*outDir); err != nil {
		fmt.Fprintf(os.Stderr, "generate devca certs: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("generated CA and %d service certificates in %s\n", len(mtls.ServiceNames), *outDir)
}

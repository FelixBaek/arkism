// Command docsite builds the static documentation site from guide/*.md and docs/guides/*.md:
// one HTML page per guide, an index, the guide images, the Markdown sources,
// llms.txt and llms-full.txt. It uses only goldmark, already a pinned module
// dependency, and fails when a guide links to a file or heading that does not
// exist.
//
//	go run ./tools/docsite -out DIR       # build into DIR (outside the checkout)
//	go run ./tools/docsite -check         # check links only
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	out := flag.String("out", "", "output directory, required unless -check (created; existing files are overwritten)")
	root := flag.String("root", ".", "repository root")
	check := flag.Bool("check", false, "check the guides' links without writing a site")
	flag.Parse()
	if *out == "" && !*check {
		fmt.Fprintln(os.Stderr, "docsite: -out DIR or -check is required")
		os.Exit(2)
	}
	site, err := load(*root)
	if err == nil && len(site.broken) > 0 {
		for _, b := range site.broken {
			fmt.Fprintln(os.Stderr, b)
		}
		err = fmt.Errorf("%d broken links", len(site.broken))
	}
	if err == nil && !*check {
		err = site.write(filepath.Clean(*out))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "docsite:", err)
		os.Exit(1)
	}
	if !*check {
		fmt.Printf("docsite: %d pages written to %s\n", len(site.pages), *out)
	}
}

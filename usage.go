package cloudrunner

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path"

	"go.einride.tech/cloudrunner/cloudconfig"
)

func printUsage(w io.Writer, config *cloudconfig.Config) {
	_, _ = fmt.Fprintf(w, "\nUsage of %s:\n\n", path.Base(os.Args[0]))
	flag.CommandLine.PrintDefaults()
	_, _ = fmt.Fprintf(w, "\nRuntime configuration of %s:\n\n", path.Base(os.Args[0]))
	config.PrintUsage(w)
}

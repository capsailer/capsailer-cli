package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/capsailer/capsailer-cli/pkg/verify"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/spf13/cobra"
)

// verifyOptions holds the flags of the verify command.
type verifyOptions struct {
	Registry           string
	Username           string
	Password           string
	TargetPrefix       string
	KeepSourceRegistry bool
	SkipTLSVerify      bool
	PlainHTTP          bool
	SkipCharts         bool
	Jobs               int
}

// runVerify checks that the registry holds every image of the bundle and every
// image its charts use. It returns an error, and so exits non-zero, when an
// image is missing or could not be checked.
func runVerify(bundlePath string, vo verifyOptions, out io.Writer) error {
	opts := verify.Options{
		Registry:           vo.Registry,
		TargetPrefix:       vo.TargetPrefix,
		KeepSourceRegistry: vo.KeepSourceRegistry,
		PlainHTTP:          vo.PlainHTTP,
		SkipTLSVerify:      vo.SkipTLSVerify,
		SkipCharts:         vo.SkipCharts,
		Jobs:               vo.Jobs,
	}
	if vo.Username != "" {
		opts.Auth = authn.FromConfig(authn.AuthConfig{Username: vo.Username, Password: vo.Password})
	}

	_, _ = fmt.Fprintf(out, "Verifying %s against %s...\n", bundlePath, vo.Registry)
	report, err := verify.Run(bundlePath, opts)
	if err != nil {
		return err
	}
	return printReport(out, report)
}

// printReport writes one line per image and a summary. It returns an error
// when the report is not OK.
func printReport(out io.Writer, r *verify.Report) error {
	for _, w := range r.Warnings {
		_, _ = fmt.Fprintf(out, "Warning: %s\n", w)
	}

	for _, c := range r.Checks {
		switch {
		case c.Err != nil:
			_, _ = fmt.Fprintf(out, "  ERROR    %s: %v\n", c.Ref, c.Err)
		case !c.Found:
			_, _ = fmt.Fprintf(out, "  MISSING  %s  (%s)\n", c.Ref, describeSources(c))
		default:
			_, _ = fmt.Fprintf(out, "  ok       %s\n", c.Ref)
		}
	}

	missing, failed := r.Missing(), r.Failed()
	if r.OK() {
		_, _ = fmt.Fprintf(out, "All %d image(s) are in the registry.\n", len(r.Checks))
		return nil
	}

	var parts []string
	if len(missing) > 0 {
		parts = append(parts, fmt.Sprintf("%d missing", len(missing)))
	}
	if len(failed) > 0 {
		parts = append(parts, fmt.Sprintf("%d could not be checked", len(failed)))
	}
	_, _ = fmt.Fprintf(out, "\n%d of %d image(s) are not confirmed in the registry: %s.\n", len(missing)+len(failed), len(r.Checks), strings.Join(parts, ", "))
	var pushable, chartOnly bool
	for _, c := range missing {
		if c.InBundle {
			pushable = true
		} else {
			chartOnly = true
		}
	}
	if pushable {
		_, _ = fmt.Fprintln(out, "Push the bundle's images with 'capsailer push --bundle ...' (use the same --target-prefix).")
	}
	if chartOnly {
		_, _ = fmt.Fprintln(out, "Images that only a chart uses are not in the bundle: add them to the manifest, or build with --chart-images=add.")
	}
	return fmt.Errorf("verification failed: %s", strings.Join(parts, ", "))
}

// describeSources says why an image is expected.
func describeSources(c verify.Check) string {
	text := strings.Join(c.Sources, ", ")
	if !c.InBundle {
		text += "; not in the bundle"
	}
	return text
}

func init() {
	verifyCmd := &cobra.Command{
		Use:   "verify",
		Short: "Check that a registry holds every image a bundle needs",
		Long: `Check that a registry holds every image a bundle needs.

For a Capsailer bundle (.tar.gz or directory) the images it carries are looked
up in the registry, and so are the images its Helm charts use. The charts are
rendered offline, with the values file from the manifest, to find those images.
A plain 'docker save' archive is checked image by image.

Run it after 'capsailer push', or as a gate in a pipeline: it exits with a
non-zero status and lists the missing images if anything is absent.

Use the same --target-prefix and --keep-source-registry as for 'capsailer push',
so the images are looked up under the names they were pushed with. For the
registry deployed by 'capsailer registry', forward its port first:

  kubectl -n capsailer-registry port-forward svc/registry 5000:5000
  capsailer verify --bundle bundle.tar.gz --external-registry localhost:5000`,
		RunE: func(cmd *cobra.Command, args []string) error {
			bundlePath, _ := cmd.Flags().GetString("bundle")
			registry, _ := cmd.Flags().GetString("external-registry")
			username, _ := cmd.Flags().GetString("username")
			passwordFlag, _ := cmd.Flags().GetString("password")
			passwordStdin, _ := cmd.Flags().GetBool("password-stdin")
			prefix, _ := cmd.Flags().GetString("target-prefix")
			keep, _ := cmd.Flags().GetBool("keep-source-registry")
			skipTLS, _ := cmd.Flags().GetBool("skip-tls-verify")
			plainHTTP, _ := cmd.Flags().GetBool("plain-http")
			skipCharts, _ := cmd.Flags().GetBool("skip-charts")
			jobs, _ := cmd.Flags().GetInt("jobs")

			password, fromFlag, err := resolvePassword(passwordFlag, passwordStdin, cmd.InOrStdin(), os.Getenv)
			if err != nil {
				return err
			}
			if fromFlag {
				fmt.Fprintf(os.Stderr, "Warning: --password is visible in the process list and shell history; use --password-stdin or %s instead.\n", passwordEnvVar)
			}

			return runVerify(bundlePath, verifyOptions{
				Registry:           registry,
				Username:           username,
				Password:           password,
				TargetPrefix:       prefix,
				KeepSourceRegistry: keep,
				SkipTLSVerify:      skipTLS,
				PlainHTTP:          plainHTTP,
				SkipCharts:         skipCharts,
				Jobs:               jobs,
			}, cmd.OutOrStdout())
		},
	}

	verifyCmd.Flags().String("bundle", "", "Path to a Capsailer bundle (file or directory) or a 'docker save' .tar archive")
	verifyCmd.Flags().String("external-registry", "", "Registry to check (e.g., harbor.example.com:5000)")
	verifyCmd.Flags().String("username", "", "Username for the registry")
	verifyCmd.Flags().String("password", "", "Password for the registry (visible in the process list; prefer --password-stdin)")
	verifyCmd.Flags().Bool("password-stdin", false, "Read the registry password from standard input (the "+passwordEnvVar+" environment variable is also honored)")
	verifyCmd.Flags().String("target-prefix", "", "Repository path the images were pushed under (same as for push)")
	verifyCmd.Flags().Bool("keep-source-registry", false, "The images were pushed with --keep-source-registry")
	verifyCmd.Flags().Bool("skip-tls-verify", false, "Skip TLS certificate verification")
	verifyCmd.Flags().Bool("plain-http", false, "Contact the registry over HTTP instead of HTTPS")
	verifyCmd.Flags().Bool("skip-charts", false, "Check only the images the bundle carries, not the images its charts use")
	verifyCmd.Flags().Int("jobs", 4, "Number of images to check at the same time")
	for _, f := range []string{"bundle", "external-registry"} {
		if err := verifyCmd.MarkFlagRequired(f); err != nil {
			fmt.Printf("Error marking flag as required: %v\n", err)
		}
	}

	rootCmd.AddCommand(verifyCmd)
}

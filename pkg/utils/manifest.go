package utils

// Manifest represents the YAML configuration for Capsailer
type Manifest struct {
	Images []string `yaml:"images"`
	Charts []Chart  `yaml:"charts"`
}

// Chart represents a Helm chart and its configuration
type Chart struct {
	Name string `yaml:"name"`
	// Repo is an http(s):// chart repository or an oci:// registry path.
	Repo       string `yaml:"repo"`
	Version    string `yaml:"version"`
	ValuesFile string `yaml:"valuesFile,omitempty"`

	// Username and PasswordEnv log in to the repository. PasswordEnv is the
	// name of an environment variable that holds the password; the password
	// itself never goes into the manifest.
	Username    string `yaml:"username,omitempty"`
	PasswordEnv string `yaml:"passwordEnv,omitempty"`
	// CAFile is a PEM file with the certificate authority of the repository.
	CAFile string `yaml:"caFile,omitempty"`
	// InsecureSkipTLSVerify turns certificate verification off.
	InsecureSkipTLSVerify bool `yaml:"insecureSkipTLSVerify,omitempty"`
}

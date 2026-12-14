// Package kubeconfig reads the kubeconfig file through which the portal reaches the cluster of a
// gateway outside its own.
package kubeconfig

import (
	"errors"
	"fmt"
	"net/url"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// Load reads the kubeconfig file at path and returns the REST config of its current context. A
// relative tokenFile or certificate-authority is read from the file's folder, and a tokenFile is
// read again while the portal runs, so a rotated token takes effect without a restart. Load
// accepts only a bearer token or token file against an https server whose certificate is checked:
// it refuses a kubeconfig that runs a command or an auth provider plugin, sends a client
// certificate, a password or an impersonation, uses a proxy, or skips the TLS check.
func Load(path string) (*rest.Config, error) {
	cfg, err := clientcmd.LoadFromFile(path)
	if err != nil {
		return nil, fmt.Errorf("kubeconfig %s: %w", path, err)
	}

	if err := clientcmd.ResolveLocalPaths(cfg); err != nil {
		return nil, fmt.Errorf("kubeconfig %s: %w", path, err)
	}

	if err := check(cfg); err != nil {
		return nil, fmt.Errorf("kubeconfig %s: %w", path, err)
	}

	rc, err := clientcmd.NewNonInteractiveClientConfig(*cfg, cfg.CurrentContext, &clientcmd.ConfigOverrides{}, nil).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("kubeconfig %s: %w", path, err)
	}

	return rc, nil
}

func check(cfg *clientcmdapi.Config) error {
	ctx, ok := cfg.Contexts[cfg.CurrentContext]
	if !ok {
		return errors.New("no current context")
	}

	cluster, ok := cfg.Clusters[ctx.Cluster]
	if !ok {
		return fmt.Errorf("no cluster %q", ctx.Cluster)
	}

	user, ok := cfg.AuthInfos[ctx.AuthInfo]
	if !ok {
		return fmt.Errorf("no user %q", ctx.AuthInfo)
	}

	return errors.Join(checkCluster(cluster), checkUser(user))
}

func checkCluster(cluster *clientcmdapi.Cluster) error {
	var errs []error

	if u, err := url.Parse(cluster.Server); err != nil || u.Scheme != "https" || u.Host == "" {
		errs = append(errs, errors.New("the server must be an https URL"))
	}

	if cluster.InsecureSkipTLSVerify {
		errs = append(errs, errors.New("insecure-skip-tls-verify is not allowed"))
	}

	if cluster.ProxyURL != "" {
		errs = append(errs, errors.New("proxy-url is not allowed"))
	}

	return errors.Join(errs...)
}

func checkUser(user *clientcmdapi.AuthInfo) error {
	refused := []struct {
		found bool
		why   string
	}{
		{user.Token == "" && user.TokenFile == "", "the user needs a token or a tokenFile"},
		{user.Exec != nil || user.AuthProvider != nil, "exec and auth-provider plugins are not allowed"},
		{user.ClientCertificate != "" || len(user.ClientCertificateData) > 0 || user.ClientKey != "" || len(user.ClientKeyData) > 0, "client certificates are not allowed"},
		{user.Username != "" || user.Password != "", "basic authentication is not allowed"},
		{user.Impersonate != "" || user.ImpersonateUID != "" || len(user.ImpersonateGroups) > 0 || len(user.ImpersonateUserExtra) > 0, "impersonation is not allowed"},
	}

	var errs []error

	for _, r := range refused {
		if r.found {
			errs = append(errs, errors.New(r.why))
		}
	}

	return errors.Join(errs...)
}

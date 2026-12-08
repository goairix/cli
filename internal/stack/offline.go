package stack

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

func checkPlanLock(root string) (bool, error) {
	return readPlanLock(root, new(imageLock))
}

func readPlanLock(root string, l *imageLock) (bool, error) {
	const name = "goairix.stack.lock"
	path := filepath.Join(root, name)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%s must be a regular file", name)
	}
	file, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = file.Close() }()
	d := yaml.NewDecoder(file)
	d.KnownFields(true)
	if err := d.Decode(l); err != nil {
		return false, fmt.Errorf("%s: %w", name, err)
	}
	if err := d.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("%s must contain exactly one document", name)
	}
	if l.Version != 1 || l.Recipe != digest(serviceRecipe) {
		return false, fmt.Errorf("%s: service recipe or version differs from installed release", name)
	}
	if !lockMatchesImage(builderTag, l.Builder) {
		return false, fmt.Errorf("%s: invalid locked builder", name)
	}
	if l.Etcd != "" && !lockMatchesImage(etcdTag, l.Etcd) {
		return false, fmt.Errorf("%s: invalid locked etcd image", name)
	}
	if l.Manager != "" && l.Manager != managerCommit {
		return false, fmt.Errorf("%s: unsupported etcd-manager commit", name)
	}
	if l.Gateway != "" && l.Gateway != gatewayCommit && l.Gateway != legacyGatewayCommit {
		return false, fmt.Errorf("%s: unsupported gateway commit", name)
	}
	if !compatibleHelper(l.Helper) {
		return false, fmt.Errorf("%s: etcd helper differs from installed release", name)
	}
	for _, ref := range keys(l.Custom) {
		if !lockMatchesImage(ref, l.Custom[ref]) {
			return false, fmt.Errorf("%s: invalid locked build image %s", name, ref)
		}
	}
	return true, nil
}

func lockMatchesImage(ref, pinned string) bool {
	if !lockedDigest.MatchString(pinned) {
		return false
	}
	repo, wantedDigest, _ := strings.Cut(ref, "@")
	if i := strings.LastIndex(repo, ":"); i > strings.LastIndex(repo, "/") {
		repo = repo[:i]
	}
	repo = strings.TrimPrefix(strings.TrimPrefix(repo, "docker.io/"), "library/")
	lockedRepo, lockedHash, _ := strings.Cut(pinned, "@")
	return lockedRepo == repo && (wantedDigest == "" || wantedDigest == lockedHash)
}

func checkPlanBuild(s ServicePlan) error {
	if err := checkLocalModules(s.Path); err != nil {
		return err
	}
	build := s.Binding.Build
	if build == nil {
		return nil
	}
	if !filepath.IsLocal(build.Dockerfile) {
		return errors.New("build Dockerfile must be inside the service build context")
	}
	ctx, err := os.OpenRoot(s.Path)
	if err != nil {
		return err
	}
	defer func() { _ = ctx.Close() }()
	data, err := ctx.ReadFile(build.Dockerfile)
	if err != nil {
		return err
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		words := strings.Fields(line)
		if len(words) != 0 && strings.EqualFold(words[0], "FROM") {
			_, err = pinRecipe(data, func(ref string) (string, error) { return ref, nil })
			return err
		}
	}
	return fmt.Errorf("%s has no FROM instruction", build.Dockerfile)
}

func planComposeServices(m Manifest) ([]string, error) {
	roles := map[string]string{}
	for _, alias := range keys(m.Services) {
		roles[alias] = "services." + alias
	}
	add := func(name, purpose string) error {
		if other, ok := roles[name]; ok {
			return fmt.Errorf("generated Compose service %s conflicts between %s and %s", name, other, purpose)
		}
		roles[name] = purpose
		return nil
	}
	if m.Gateway != nil && m.Gateway.Mode == "managed" {
		if err := add("gateway", "managed gateway"); err != nil {
			return nil, err
		}
	}
	for _, alias := range keys(m.Backends) {
		b := m.Backends[alias]
		if b.Mode == "managed" {
			for _, role := range []string{"api", "web"} {
				if err := add("manager-"+alias+"-"+role, "backends."+alias); err != nil {
					return nil, err
				}
			}
			for i := 1; i <= b.Members; i++ {
				if err := add(fmt.Sprintf("etcd-%s-%d", alias, i), "backends."+alias); err != nil {
					return nil, err
				}
			}
		}
	}
	for _, alias := range keys(m.Services) {
		if dynamicPublisher(m, ServicePlan{Binding: m.Services[alias]}) {
			if err := add("ns-"+alias, "network namespace for "+alias); err != nil {
				return nil, err
			}
		}
	}
	return keys(roles), nil
}

func checkPlanPorts(m Manifest) error {
	type binding struct {
		owner string
		ip    netip.Addr
	}
	ports := map[int][]binding{}
	check := func(owner, addr string) error {
		if addr == "" {
			return nil
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return err
		}
		var ip netip.Addr
		if host != "" {
			ip, err = netip.ParseAddr(host)
			if err != nil {
				return fmt.Errorf("%s: host IP required for published port %s", owner, addr)
			}
			ip = ip.Unmap()
		}
		number, err := strconv.Atoi(port)
		if err != nil {
			return err
		}
		for _, prev := range ports[number] {
			if !ip.IsValid() || !prev.ip.IsValid() || ip == prev.ip || (ip.BitLen() == prev.ip.BitLen() && (ip.IsUnspecified() || prev.ip.IsUnspecified())) {
				return fmt.Errorf("host port %s for %s overlaps port reserved by %s", addr, owner, prev.owner)
			}
		}
		ports[number] = append(ports[number], binding{owner, ip})
		return nil
	}
	if g := m.Gateway; g != nil && g.Mode == "managed" {
		if err := check("gateway.listen", g.Listen); err != nil {
			return err
		}
	}
	for _, name := range keys(m.Services) {
		if h := m.Services[name].HTTP; h != nil {
			if err := check("services."+name+".http.publish", h.Publish); err != nil {
				return err
			}
		}
	}
	return nil
}

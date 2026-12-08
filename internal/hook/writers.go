package hook

import (
	"net/url"
	"path"
	"strings"
)

// copyLike checks cp, mv, ln, install, rsync and scp: the destination is the
// last operand (or -t DIR); recursive copies write files the hook cannot
// list, so their destination is checked as a tree.
func (e *evaluator) copyLike(name string, values []string, dir dirState) {
	recursive := name == "rsync" || name == "scp" && hasShortOption(values, "r") ||
		oneOf(name, "cp", "ditto") && (hasShortOption(values, "rRa") || longOptionIn(values, "--recursive", "--archive")) ||
		name == "mv"
	var target string
	for i, v := range values {
		switch {
		case v == "-t" && i+1 < len(values):
			target = values[i+1]
		case strings.HasPrefix(v, "--target-directory="):
			target = strings.TrimPrefix(v, "--target-directory=")
		}
	}
	operands := positionals(values)
	if name == "rsync" && (longOptionIn(values, "--rsh", "--rsync-path", "--files-from", "--include-from", "--exclude-from", "--filter") || hasShortOption(values, "e")) {
		e.refuse(runnerReason("rsync"))
		return
	}
	if target == "" {
		if len(operands) < 2 {
			e.refuse(plantReason)
			return
		}
		target = operands[len(operands)-1]
		operands = operands[:len(operands)-1]
	}
	if strings.Contains(target, ":") && oneOf(name, "rsync", "scp") {
		return // a remote destination
	}
	if name == "ln" {
		// A link into, or pointing at, a location that runs later plants it.
		for _, source := range operands {
			if full := absDir(source, dir); !full.known || runLater(full.path) || runLater(resolveExisting(full.path)) {
				e.refuse(plantReason)
				return
			}
		}
	}
	if recursive {
		e.writeTree(plainWord(target), dir)
		return
	}
	full := absDir(target, dir)
	if !full.known {
		e.refuse(plantReason)
		return
	}
	if len(operands) > 1 || isDir(resolveExisting(full.path)) {
		for _, source := range operands {
			e.writePath(path.Join(target, path.Base(source)), dir)
		}
		return
	}
	e.writePath(target, dir)
}

// downloadOptions lists the curl and wget options the hook understands. Any
// other option is refused: many write files (curl -D, -c, --trace, --libcurl,
// -w %output, wget -o, -a, -P) or read commands from somewhere the hook cannot
// see. Long options must be written in full, so an abbreviation cannot name
// something else.
type downloadOptions struct {
	flags, valued, output string // short option letters
	longFlags, longValued map[string]bool
	longOutput            string
}

var downloaders = map[string]downloadOptions{
	"curl": {
		flags: "sSfLkvIiG#qgN46ZO", valued: "oHXdAumrxFTbYyEe", output: "o",
		longFlags: set("--silent", "--show-error", "--fail", "--fail-with-body", "--location", "--insecure", "--verbose",
			"--head", "--include", "--get", "--compressed", "--remote-name", "--remote-name-all", "--http1.1", "--http2",
			"--globoff", "--no-progress-meter", "--progress-bar", "--ipv4", "--ipv6", "--no-buffer", "--fail-early",
			"--location-trusted", "--no-keepalive", "--tcp-nodelay", "--parallel"),
		longValued: set("--output", "--header", "--request", "--data", "--data-raw", "--data-binary", "--data-urlencode",
			"--json", "--user-agent", "--user", "--max-time", "--connect-timeout", "--retry", "--retry-delay",
			"--retry-max-time", "--range", "--proxy", "--form", "--form-string", "--upload-file", "--cookie", "--cacert",
			"--cert", "--key", "--referer", "--url", "--max-filesize", "--limit-rate", "--oauth2-bearer", "--max-redirs",
			"--resolve", "--speed-limit", "--speed-time", "--proto", "--proto-redir"),
		longOutput: "--output",
	},
	"wget": {
		flags: "qvSNc46", valued: "OTtU", output: "O",
		longFlags: set("--quiet", "--verbose", "--no-verbose", "--server-response", "--continue", "--spider",
			"--no-check-certificate", "--no-clobber", "--show-progress", "--no-cache", "--https-only", "--inet4-only",
			"--inet6-only"),
		longValued: set("--output-document", "--tries", "--timeout", "--header", "--user-agent", "--method", "--body-data",
			"--post-data", "--user", "--password", "--progress", "--wait", "--read-timeout", "--connect-timeout",
			"--dns-timeout", "--max-redirect"),
		longOutput: "--output-document",
	},
}

// download checks curl and wget output files.
func (e *evaluator) download(name string, values []string, dir dirState) {
	opts := downloaders[name]
	var outputs, urls []string
	remoteName, spider := false, false
	refuse := func(option string) {
		e.refuse(notUnderstood(name + " " + option + " is not an option the hook follows; it may write a file or read options from elsewhere"))
	}
	for i := 0; i < len(values); i++ {
		v := values[i]
		switch {
		case v == "--":
			urls = append(urls, values[i+1:]...)
			i = len(values)
		case strings.HasPrefix(v, "--"):
			option, value, hasValue := strings.Cut(v, "=")
			switch {
			case opts.longFlags[option] && !hasValue:
				remoteName = remoteName || oneOf(option, "--remote-name", "--remote-name-all")
				spider = spider || option == "--spider"
			case opts.longValued[option]:
				if !hasValue {
					if i+1 >= len(values) {
						refuse(option)
						return
					}
					i++
					value = values[i]
				}
				if option == opts.longOutput {
					outputs = append(outputs, value)
				}
			default:
				refuse(option)
				return
			}
		case name == "wget" && oneOf(v, "-nv", "-nc"):
		case len(v) > 1 && v[0] == '-':
			for k := 1; k < len(v); k++ {
				letter := v[k]
				if strings.IndexByte(opts.flags, letter) >= 0 {
					remoteName = remoteName || name == "curl" && letter == 'O'
					continue
				}
				if strings.IndexByte(opts.valued, letter) < 0 {
					refuse("-" + string(letter))
					return
				}
				value := v[k+1:]
				if value == "" {
					if i+1 >= len(values) {
						refuse("-" + string(letter))
						return
					}
					i++
					value = values[i]
				}
				if strings.IndexByte(opts.output, letter) >= 0 {
					outputs = append(outputs, value)
				}
				break
			}
		default:
			urls = append(urls, v)
		}
	}
	if spider {
		return
	}
	if remoteName || name == "wget" && len(outputs) == 0 {
		for _, raw := range urls {
			if strings.Contains(raw, paramSentinel) {
				e.refuse(plantReason) // the file is named after a computed URL
				return
			}
			u, err := url.Parse(raw)
			base := ""
			if err == nil {
				base = path.Base(u.Path)
			}
			if base == "" || base == "/" || base == "." {
				base = "index.html"
			}
			outputs = append(outputs, base)
		}
	}
	for _, out := range outputs {
		if out == "-" {
			continue
		}
		if strings.Contains(out, paramSentinel) {
			e.refuse(plantReason)
			return
		}
		e.writePath(out, dir)
	}
}

// extract checks archive extraction, patches and decompression, whose file
// names come from the archive, patch or operand.
func (e *evaluator) extract(name string, values []string, dir dirState) {
	valueOf := func(short string, long ...string) (string, bool) {
		for i, v := range values {
			if v == short && i+1 < len(values) {
				return values[i+1], true
			}
			if short != "" && strings.HasPrefix(v, short) && len(v) > len(short) && !strings.HasPrefix(v, "--") {
				return v[len(short):], true
			}
			option, value, hasValue := strings.Cut(v, "=")
			for _, l := range long {
				if len(option) > 2 && strings.HasPrefix(l, option) {
					if hasValue {
						return value, true
					}
					if i+1 < len(values) {
						return values[i+1], true
					}
				}
			}
		}
		return "", false
	}
	count := func(short string, long ...string) int {
		n := 0
		for _, v := range values {
			option, _, _ := strings.Cut(v, "=")
			if v == short || short != "" && strings.HasPrefix(v, short) && !strings.HasPrefix(v, "--") || longOptionIn([]string{option}, long...) {
				n++
			}
		}
		return n
	}
	tree := func(dest string, ok bool) {
		if !ok || dest == "" {
			e.refuse(plantReason)
			return
		}
		e.writeTree(plainWord(dest), dir)
	}
	switch name {
	case "tar", "bsdtar", "gtar":
		if longOptionIn(values, "--to-command", "--checkpoint-action", "--use-compress-program", "--info-script", "--new-volume-script", "--rsh-command", "--absolute-names") ||
			hasShortOption(values, "IFP") {
			e.refuse(runnerReason(name))
			return
		}
		bundle := len(values) > 0 && !strings.HasPrefix(values[0], "-") && strings.Contains(values[0], "x")
		if bundle && strings.ContainsAny(values[0], "IFP") {
			e.refuse(runnerReason(name))
			return
		}
		if bundle || hasShortOption(values, "x") || longOptionIn(values, "--extract", "--get") {
			if count("-C", "--directory", "--cd") > 1 || bundle && strings.Contains(values[0], "C") {
				e.refuse(plantReason) // a later -C moves where members are written
				return
			}
			tree(valueOf("-C", "--directory", "--cd"))
			return
		}
		if out, ok := valueOf("-f", "--file"); ok && (bundle || hasShortOption(values, "c") || longOptionIn(values, "--create")) && out != "-" {
			e.writePath(out, dir)
		}
	case "unzip":
		if hasShortOption(values, "ltvZpz") {
			return // lists, tests or prints
		}
		if count("-d") > 1 {
			e.refuse(plantReason)
			return
		}
		tree(valueOf("-d"))
	case "patch":
		if longOptionIn(values, "--dry-run") || hasShortOption(values, "C") {
			return
		}
		e.refuse(plantReason) // the patch names the files it writes
	case "gzip", "bzip2", "xz", "zstd":
		if !hasShortOption(values, "d") && !longOptionIn(values, "--decompress") {
			e.decompressed(values, dir, false)
			return
		}
		e.decompressed(values, dir, true)
	case "gunzip", "bunzip2", "unxz", "unzstd":
		e.decompressed(values, dir, true)
	default: // 7z, cpio, ar, ditto
		e.refuse(plantReason)
	}
}

// decompressed checks the files gzip and friends write next to their
// operands, unless they write to stdout.
func (e *evaluator) decompressed(values []string, dir dirState, decompress bool) {
	for _, v := range values {
		if v == "--" {
			break
		}
		if strings.HasPrefix(v, "--") && !oneOf(v, "--stdout", "--to-stdout", "--test", "--list", "--keep", "--force", "--quiet", "--verbose", "--decompress", "--uncompress", "--no-name") ||
			len(v) > 1 && v[0] == '-' && v[1] != '-' && strings.Trim(v[1:], "cdtlkfqvn123456789") != "" {
			e.refuse(plantReason) // -o, -S and -N choose the file name written
			return
		}
	}
	if hasShortOption(values, "ctl") || longOptionIn(values, "--stdout", "--to-stdout", "--test", "--list") {
		return
	}
	for _, p := range positionals(values) {
		out := p + ".gz"
		if decompress {
			out = strings.TrimSuffix(p, path.Ext(p))
		}
		e.writePath(out, dir)
	}
}

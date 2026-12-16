package devserver

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// match is what a command line says about a development server.
type match struct {
	name string
	// needsRailsMarkers marks a command line that only means Rails when the
	// working directory looks like a Rails application.
	needsRailsMarkers bool
	// servesFromPublic marks a server that runs in the public/ folder of its
	// project.
	servesFromPublic bool
	// projectRouter is the router script of a PHP built-in server that only
	// means Laravel when it belongs to the application being served.
	projectRouter string
}

const laravelRouter = "/laravel/framework/src/Illuminate/Foundation/resources/server.php"

var (
	jsRuntime   = regexp.MustCompile(`^(node|nodejs|bun)$`)
	pythonName  = regexp.MustCompile(`^(?i:python|pypy)(\d+(\.\d+)*)?$`)
	rubyName    = regexp.MustCompile(`^ruby(\d+(\.\d+)*)?$`)
	phpName     = regexp.MustCompile(`^php(\d+(\.\d+)*)?$`)
	pumaVersion = regexp.MustCompile(`^\d+\.\d+`)
)

// Interpreter flags that take the next argument as their value, and flags after
// which no script file follows.
var (
	jsValueFlags     = []string{"-r", "--require", "--import", "--loader", "--experimental-loader"}
	jsCodeFlags      = []string{"-e", "--eval", "-p", "--print"}
	pythonValueFlags = []string{"-W", "-X"}
	rubyValueFlags   = []string{"-I", "-r"}
	rubyCodeFlags    = []string{"-e"}
	phpValueFlags    = []string{"-d", "-c"}
	phpCodeFlags     = []string{"-r", "-S"}
)

// matchCommandLine recognises the known development server command lines.
// Anything ambiguous is not matched.
func matchCommandLine(cmdline []string) (match, bool) {
	if len(cmdline) == 0 {
		return match{}, false
	}
	if m, ok := matchRetitled(cmdline); ok {
		return m, true
	}
	program, args := path.Base(cmdline[0]), cmdline[1:]
	switch {
	case jsRuntime.MatchString(program):
		return matchJS(script(args, jsValueFlags, jsCodeFlags))
	case pythonName.MatchString(program):
		return matchPython(args)
	case rubyName.MatchString(program):
		return matchRuby(script(args, rubyValueFlags, rubyCodeFlags))
	case phpName.MatchString(program):
		return matchPHP(args)
	}
	// A script started under its own name.
	for _, matcher := range []func([]string) (match, bool){matchJS, matchDjango, matchRuby} {
		if m, ok := matcher(cmdline); ok {
			return m, true
		}
	}
	return match{}, false
}

// script skips the interpreter flags and returns the script followed by its
// arguments, or nil when the interpreter runs no script file.
func script(args, valueFlags, codeFlags []string) []string {
	for i := 0; i < len(args); i++ {
		switch {
		case slices.Contains(codeFlags, args[i]):
			return nil
		case slices.Contains(valueFlags, args[i]):
			i++
		case !strings.HasPrefix(args[i], "-"):
			return args[i:]
		}
	}
	return nil
}

// matchRetitled recognises processes that replaced their command line with a
// title. Linux keeps the title in one argument, ps splits it at spaces.
func matchRetitled(cmdline []string) (match, bool) {
	words := strings.Fields(strings.Join(cmdline, " "))
	if len(words) == 0 {
		return match{}, false
	}
	puma := match{name: "Rails", needsRailsMarkers: true}
	switch {
	case words[0] == "next-server" && (len(words) == 1 || strings.HasPrefix(words[1], "(v")):
		return match{name: "Next.js"}, true
	case words[0] == "puma" && len(words) > 2 && pumaVersion.MatchString(words[1]) && strings.HasPrefix(words[2], "("):
		return puma, true
	case words[0] == "puma:" && len(words) > 2 && words[1] == "cluster" && words[2] == "worker":
		return puma, true
	}
	return match{}, false
}

// matchJS recognises Vite and Next.js from a script and its arguments.
func matchJS(argv []string) (match, bool) {
	if len(argv) == 0 {
		return match{}, false
	}
	file := argv[0]
	switch base := path.Base(file); {
	case base == "vite" || strings.HasSuffix(file, "/vite/bin/vite.js"):
		return match{name: "Vite"}, true
	case base == "next" && len(argv) > 1 && (argv[1] == "dev" || argv[1] == "start"):
		return match{name: "Next.js"}, true
	}
	return match{}, false
}

// matchPython recognises "-m http.server" and Django from the arguments of a
// Python interpreter.
func matchPython(args []string) (match, bool) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-m":
			return matchModule(args[i+1:])
		case strings.HasPrefix(arg, "-m"):
			return matchModule([]string{arg[len("-m"):]})
		case arg == "-c":
			return match{}, false
		case slices.Contains(pythonValueFlags, arg):
			i++
		case !strings.HasPrefix(arg, "-"):
			return matchDjango(args[i:])
		}
	}
	return match{}, false
}

func matchModule(argv []string) (match, bool) {
	if len(argv) > 0 && argv[0] == "http.server" {
		return match{name: "http.server"}, true
	}
	return match{}, false
}

func matchDjango(argv []string) (match, bool) {
	if len(argv) < 2 || argv[1] != "runserver" {
		return match{}, false
	}
	switch path.Base(argv[0]) {
	case "manage.py", "django-admin", "django-admin.py":
		return match{name: "Django"}, true
	}
	return match{}, false
}

func matchRuby(argv []string) (match, bool) {
	if len(argv) > 1 && path.Base(argv[0]) == "rails" && (argv[1] == "server" || argv[1] == "s") {
		return match{name: "Rails"}, true
	}
	return match{}, false
}

// matchPHP recognises "artisan serve" and the built-in web server it starts,
// which is told apart by the router script of the Laravel framework.
func matchPHP(args []string) (match, bool) {
	laravel := match{name: "Laravel", servesFromPublic: true}
	if len(args) > 2 && args[0] == "-S" {
		// ps splits a router path that contains spaces.
		router := path.Clean(strings.Join(args[2:], " "))
		// Laravel names the router relative to its Console folder, which
		// path.Clean resolves.
		if strings.HasSuffix(router, laravelRouter) {
			return laravel, true
		}
		// Laravel prefers a server.php in the application folder.
		if path.IsAbs(router) && path.Base(router) == "server.php" {
			laravel.projectRouter = router
			return laravel, true
		}
		return match{}, false
	}
	argv := script(args, phpValueFlags, phpCodeFlags)
	if len(argv) > 1 && path.Base(argv[0]) == "artisan" && argv[1] == "serve" {
		return laravel, true
	}
	return match{}, false
}

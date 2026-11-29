package junit

import (
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	mavenUnit        = "test"
	mavenIntegration = "integration-test"
)

type mavenProject struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Packaging  string `xml:"packaging"`
	Parent     struct {
		GroupID string `xml:"groupId"`
	} `xml:"parent"`
	Modules  []string `xml:"modules>module"`
	Profiles []struct {
		Modules []string `xml:"modules>module"`
	} `xml:"profiles>profile"`
	Properties struct {
		Skip      string `xml:"maven.test.skip"`
		SkipTests string `xml:"skipTests"`
		SkipITs   string `xml:"skipITs"`
	} `xml:"properties"`
	Build struct {
		Directory           string        `xml:"directory"`
		TestOutputDirectory string        `xml:"testOutputDirectory"`
		Plugins             []mavenPlugin `xml:"plugins>plugin"`
	} `xml:"build"`
}

func (p mavenProject) coordinates() string {
	group := p.GroupID
	if group == "" {
		group = p.Parent.GroupID
	}
	return group + ":" + p.ArtifactID
}

func (p mavenProject) modules() []string {
	modules := slices.Clone(p.Modules)
	for _, profile := range p.Profiles {
		modules = append(modules, profile.Modules...)
	}
	return modules
}

func readMavenProject(dir string) (mavenProject, []byte, error) {
	var p mavenProject
	data, err := os.ReadFile(filepath.Join(dir, "pom.xml"))
	if err != nil {
		return p, nil, err
	}
	err = xml.Unmarshal(data, &p)
	return p, data, err
}

func mavenRoot(dir string) string {
	root := dir
	for parent := filepath.Dir(dir); parent != dir; dir, parent = parent, filepath.Dir(parent) {
		p, _, err := readMavenProject(parent)
		if err != nil {
			continue
		}
		for _, module := range p.modules() {
			if filepath.Clean(filepath.Join(parent, module)) == root {
				root = parent
				break
			}
		}
	}
	return root
}

func walkMavenProjects(root string, visit func(string, mavenProject, []byte) bool) bool {
	seen := map[string]bool{}
	var walk func(string) bool
	walk = func(dir string) bool {
		dir = filepath.Clean(dir)
		if seen[dir] {
			return false
		}
		seen[dir] = true
		p, data, err := readMavenProject(dir)
		if err != nil {
			return false
		}
		if visit(dir, p, data) {
			return true
		}
		for _, module := range p.modules() {
			if walk(filepath.Join(dir, module)) {
				return true
			}
		}
		return false
	}
	return walk(root)
}

func hasMavenPlatform(root string) bool {
	return walkMavenProjects(root, func(_ string, _ mavenProject, data []byte) bool {
		for _, marker := range []string{"junit-jupiter", "junit-platform", "junit-vintage", "kotest-runner-junit5", "spring-boot-starter-test"} {
			if strings.Contains(string(data), marker) {
				return true
			}
		}
		return false
	})
}

type mavenPlugin struct {
	GroupID       string      `xml:"groupId"`
	ArtifactID    string      `xml:"artifactId"`
	Configuration mavenConfig `xml:"configuration"`
	Executions    []struct {
		ID            string      `xml:"id"`
		Phase         string      `xml:"phase"`
		Goals         []string    `xml:"goals>goal"`
		Configuration mavenConfig `xml:"configuration"`
	} `xml:"executions>execution"`
}

type mavenConfig struct {
	TestClassesDirectory string   `xml:"testClassesDirectory"`
	ReportsDirectory     string   `xml:"reportsDirectory"`
	ReportNameSuffix     string   `xml:"reportNameSuffix"`
	Includes             []string `xml:"includes>include"`
	Excludes             []string `xml:"excludes>exclude"`
	IncludesFile         string   `xml:"includesFile"`
	ExcludesFile         string   `xml:"excludesFile"`
	Skip                 string   `xml:"skip"`
	SkipTests            string   `xml:"skipTests"`
	SkipITs              string   `xml:"skipITs"`
	DisableXMLReport     string   `xml:"disableXmlReport"`
}

func (c mavenConfig) merged(override mavenConfig) mavenConfig {
	for _, pair := range []struct {
		dest  *string
		value string
	}{
		{&c.TestClassesDirectory, override.TestClassesDirectory}, {&c.ReportsDirectory, override.ReportsDirectory},
		{&c.ReportNameSuffix, override.ReportNameSuffix},
		{&c.IncludesFile, override.IncludesFile}, {&c.ExcludesFile, override.ExcludesFile},
		{&c.Skip, override.Skip}, {&c.SkipTests, override.SkipTests}, {&c.SkipITs, override.SkipITs}, {&c.DisableXMLReport, override.DisableXMLReport},
	} {
		if pair.value != "" {
			*pair.dest = pair.value
		}
	}
	if override.Includes != nil {
		c.Includes = override.Includes
	}
	if override.Excludes != nil {
		c.Excludes = override.Excludes
	}
	return c
}

type mavenTarget struct {
	Task             string
	Project          string
	BaseDir          string
	Phase            string
	ClassesDir       string
	ReportsDir       string
	ReportNameSuffix string
	Includes         []string
	Excludes         []string
}

func mavenPath(base, value string) string {
	if filepath.IsAbs(value) {
		return filepath.Clean(value)
	}
	return filepath.Join(base, value)
}

func pluginPhase(plugin mavenPlugin) string {
	if plugin.GroupID != "" && plugin.GroupID != "org.apache.maven.plugins" {
		return ""
	}
	switch plugin.ArtifactID {
	case "maven-surefire-plugin":
		return mavenUnit
	case "maven-failsafe-plugin":
		return mavenIntegration
	default:
		return ""
	}
}

func mavenPatterns(base, file string, inline, defaults []string) ([]string, error) {
	patterns := slices.Clone(inline)
	if file != "" {
		data, err := os.ReadFile(mavenPath(base, file))
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, "#") {
				patterns = append(patterns, line)
			}
		}
	}
	if len(patterns) == 0 {
		patterns = defaults
	}
	return patterns, nil
}

func targetFor(project mavenProject, base, phase, execution string, config mavenConfig) (mavenTarget, error) {
	group := project.coordinates()
	classes := config.TestClassesDirectory
	if classes == "" {
		classes = project.Build.TestOutputDirectory
	}
	reports := config.ReportsDirectory
	if reports == "" {
		name := "surefire-reports"
		if phase == mavenIntegration {
			name = "failsafe-reports"
		}
		reports = filepath.Join(project.Build.Directory, name)
	}
	defaults := []string{"**/Test*.java", "**/*Test.java", "**/*Tests.java", "**/*TestCase.java"}
	if phase == mavenIntegration {
		defaults = []string{"**/IT*.java", "**/*IT.java", "**/*ITCase.java"}
	}
	includes, err := mavenPatterns(base, config.IncludesFile, config.Includes, defaults)
	if err != nil {
		return mavenTarget{}, err
	}
	excludes, err := mavenPatterns(base, config.ExcludesFile, config.Excludes, []string{"**/*$*"})
	if err != nil {
		return mavenTarget{}, err
	}
	if config.DisableXMLReport == "true" {
		return mavenTarget{}, fmt.Errorf("Maven XML reports are disabled for %s %s", group, phase)
	}
	return mavenTarget{Task: "maven:" + group + ":" + phase + ":" + execution, Project: group, BaseDir: base, Phase: phase, ClassesDir: mavenPath(base, classes), ReportsDir: mavenPath(base, reports), ReportNameSuffix: config.ReportNameSuffix, Includes: includes, Excludes: excludes}, nil
}

func (p mavenProject) targets(base string) ([]mavenTarget, error) {
	if p.Packaging == "pom" || p.Properties.Skip == "true" || p.Properties.SkipTests == "true" {
		return nil, nil
	}
	var targets []mavenTarget
	for _, plugin := range p.Build.Plugins {
		phase := pluginPhase(plugin)
		if phase == "" || (phase == mavenIntegration && p.Properties.SkipITs == "true") {
			continue
		}
		for _, execution := range plugin.Executions {
			if execution.Phase == "none" || !slices.Contains(execution.Goals, phase) {
				continue
			}
			cfg := plugin.Configuration.merged(execution.Configuration)
			if cfg.Skip == "true" || cfg.SkipTests == "true" || (phase == mavenIntegration && cfg.SkipITs == "true") {
				continue
			}
			target, err := targetFor(p, base, phase, execution.ID, cfg)
			if err != nil {
				return nil, err
			}
			targets = append(targets, target)
		}
	}
	return targets, nil
}

func effectiveMavenTargets(root string, data []byte) ([]mavenTarget, error) {
	var reactor struct {
		Projects []mavenProject `xml:"project"`
	}
	if err := xml.Unmarshal(data, &reactor); err != nil {
		return nil, err
	}
	if len(reactor.Projects) == 0 {
		var project mavenProject
		if err := xml.Unmarshal(data, &project); err != nil {
			return nil, err
		}
		if project.ArtifactID == "" {
			return nil, fmt.Errorf("Maven effective POM contains no projects")
		}
		reactor.Projects = []mavenProject{project}
	}
	bases := map[string]string{}
	walkMavenProjects(root, func(dir string, p mavenProject, _ []byte) bool { bases[p.coordinates()] = dir; return false })
	var result []mavenTarget
	for _, project := range reactor.Projects {
		base := bases[project.coordinates()]
		if base == "" {
			base = filepath.Dir(project.Build.Directory)
		}
		targets, err := project.targets(base)
		if err != nil {
			return nil, err
		}
		result = append(result, targets...)
	}
	return result, nil
}

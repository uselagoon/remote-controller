package e2e

import (
	"fmt"
	"os/exec"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/uselagoon/remote-controller/test/utils"
)

// qosBuildCount is the number of builds queued by the build qos test, each in its own environment.
const qosBuildCount = 15

// qosBuild is the data used to render the build qos message template.
type qosBuild struct {
	Name            string
	Namespace       string
	Environment     string
	GitReference    string
	EnvironmentType string
}

// newQoSBuild returns the nth build of the qos test, the first is the production environment and the rest dev1, dev2...
func newQoSBuild(n int) qosBuild {
	if n == 1 {
		return qosBuild{Name: "xpyz5m1", Namespace: "nginx-example-main", Environment: "main", GitReference: "main", EnvironmentType: "production"}
	}
	environment := fmt.Sprintf("dev%d", n-1)
	return qosBuild{
		Name:            fmt.Sprintf("xpyz5m%d", n),
		Namespace:       fmt.Sprintf("nginx-example-%s", environment),
		Environment:     environment,
		GitReference:    "test",
		EnvironmentType: "development",
	}
}

// qosEnvironments returns the environments created by the build qos test.
func qosEnvironments() []string {
	environments := make([]string, 0, qosBuildCount)
	for i := 1; i <= qosBuildCount; i++ {
		environments = append(environments, newQoSBuild(i).Environment)
	}
	return environments
}

func testBuildQoS(timeout string, duration, interval time.Duration) {
	builds := make([]qosBuild, 0, qosBuildCount)
	for i := 1; i <= qosBuildCount; i++ {
		builds = append(builds, newQoSBuild(i))
	}

	ginkgo.By("validating that lagoonbuilds are queing")
	for _, build := range builds {
		ginkgo.By("creating a LagoonBuild resource via rabbitmq")
		err := utils.PublishTemplate("test/e2e/testdata/templates/qos-build.json.tmpl", build)
		gomega.ExpectWithOffset(1, err).NotTo(gomega.HaveOccurred())
		time.Sleep(1 * time.Second)
	}
	time.Sleep(5 * time.Second)
	for _, build := range builds {
		ginkgo.By("validating that the LagoonBuild build pod is created")
		verifyBuildPodCreates := func() error {
			// Validate pod status
			cmd := exec.Command(
				utils.Kubectl(),
				"-n", build.Namespace,
				"wait",
				"--for=create",
				"pod",
				fmt.Sprintf("lagoon-build-%s", build.Name),
				fmt.Sprintf("--timeout=%s", timeout),
			)
			_, err := utils.Run(cmd)
			return err
		}
		gomega.EventuallyWithOffset(1, verifyBuildPodCreates, duration, interval).Should(gomega.Succeed())
		ginkgo.By("validating that the lagoon-build pod completes as expected")
		verifyBuildPodCompletes := func() error {
			// Validate pod status
			cmd := exec.Command(utils.Kubectl(), "get",
				"pods", fmt.Sprintf("lagoon-build-%s", build.Name), "-o", "jsonpath={.status.phase}",
				"-n", build.Namespace,
			)
			status, err := utils.Run(cmd)
			gomega.ExpectWithOffset(2, err).NotTo(gomega.HaveOccurred())
			if string(status) != "Succeeded" {
				return fmt.Errorf("build pod in %s status", status)
			}
			return nil
		}
		gomega.EventuallyWithOffset(1, verifyBuildPodCompletes, duration, interval).Should(gomega.Succeed())
	}

}

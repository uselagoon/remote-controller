package e2e

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/uselagoon/remote-controller/test/utils"
)

const dockerHostName = "lagoon-remote-docker-host"

// qosTotalBuilds is the --qos-total-builds value in the controller config, which is the limit with a single docker-host.
const qosTotalBuilds = 5

type qosSample struct {
	activeBuildPods int
	pendingBuilds   int
	readyBefore     int
	readyAfter      int
}

func countLines(output []byte, match func(string) bool) int {
	count := 0
	for _, line := range strings.Fields(string(output)) {
		if match(line) {
			count++
		}
	}
	return count
}

func readyHosts() int {
	out, err := exec.Command(utils.Kubectl(), "-n", "lagoon", "get", "lagoondockerhost", dockerHostName,
		"-o", "jsonpath={.status.readyReplicas}").Output()
	if err != nil {
		return -1
	}
	ready, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return ready
}

// sampleQoS records the number of active build pods, pending builds and ready docker-hosts until stop is closed.
func sampleQoS(stop <-chan struct{}, done chan<- []qosSample) {
	var samples []qosSample
	for {
		select {
		case <-stop:
			done <- samples
			return
		case <-time.After(time.Second):
		}
		readyBefore := readyHosts()
		pods, err := exec.Command(utils.Kubectl(), "get", "pods", "-A", "-l", "lagoon.sh/jobType=build",
			"-o", "jsonpath={range .items[*]}{.status.phase}{\"\\n\"}{end}").Output()
		if err != nil {
			continue
		}
		builds, err := exec.Command(utils.Kubectl(), "get", "lagoonbuilds", "-A",
			"-o", "jsonpath={range .items[*]}{.metadata.labels.lagoon\\.sh/buildStatus}{\"\\n\"}{end}").Output()
		if err != nil {
			continue
		}
		samples = append(samples, qosSample{
			activeBuildPods: countLines(pods, func(phase string) bool { return phase == "Pending" || phase == "Running" }),
			pendingBuilds:   countLines(builds, func(status string) bool { return strings.EqualFold(status, "pending") }),
			readyBefore:     readyBefore,
			readyAfter:      readyHosts(),
		})
	}
}

func dockerHostField(jsonpath string) (string, error) {
	cmd := exec.Command(utils.Kubectl(), "-n", "lagoon", "get", "lagoondockerhost", dockerHostName,
		"-o", fmt.Sprintf("jsonpath=%s", jsonpath))
	out, err := utils.Run(cmd)
	return strings.TrimSpace(string(out)), err
}

func waitForDockerHostReady(replicas string, duration, interval time.Duration) {
	verify := func() error {
		spec, err := dockerHostField("{.spec.replicas}")
		if err != nil {
			return err
		}
		ready, err := dockerHostField("{.status.readyReplicas}")
		if err != nil {
			return err
		}
		if ready != replicas {
			return fmt.Errorf("docker-host has %s ready replicas (spec %s), expected %s", ready, spec, replicas)
		}
		return nil
	}
	gomega.EventuallyWithOffset(2, verify, duration, interval).Should(gomega.Succeed())
}

func testDockerHostScaling(namespace, timeout string, duration, interval time.Duration) {
	ginkgo.By("validating that the controller is watching the LagoonDockerHost")
	logs, err := controllerLogs(namespace)
	gomega.ExpectWithOffset(1, err).NotTo(gomega.HaveOccurred())
	gomega.ExpectWithOffset(1, logs).NotTo(gomega.ContainSubstring("LagoonDockerHost CRD not available"))

	ginkgo.By("setting the docker-host pool to a single docker-host")
	cmd := exec.Command(utils.Kubectl(), "-n", "lagoon", "patch", "lagoondockerhost", dockerHostName,
		"--type=merge", "-p", `{"spec":{"minReplicas":1,"replicas":1}}`)
	_, err = utils.Run(cmd)
	gomega.ExpectWithOffset(1, err).NotTo(gomega.HaveOccurred())
	waitForDockerHostReady("1", duration, interval)

	ginkgo.By("running the build qos test, the queue should scale the docker-hosts up")
	stop := make(chan struct{})
	done := make(chan []qosSample, 1)
	go sampleQoS(stop, done)
	testBuildQoS(timeout, duration, interval)
	close(stop)
	samples := <-done

	ginkgo.By("validating that builds were queued and limited by the number of ready docker-hosts")
	queued, scaledUp := false, false
	peakActive := map[int]int{}
	for _, sample := range samples {
		if sample.pendingBuilds > 0 {
			queued = true
		}
		if sample.readyAfter > 1 {
			scaledUp = true
		}
		// only trust samples where the number of ready hosts did not change while sampling
		if sample.readyBefore == sample.readyAfter && sample.readyAfter > 0 && sample.activeBuildPods > peakActive[sample.readyAfter] {
			peakActive[sample.readyAfter] = sample.activeBuildPods
		}
	}
	ginkgo.GinkgoWriter.Printf("peak active build pods by ready docker-hosts: %v (%d samples)\n", peakActive, len(samples))
	gomega.ExpectWithOffset(1, queued).To(gomega.BeTrue(), "expected builds to be queued while the docker-host was at capacity")
	gomega.ExpectWithOffset(1, scaledUp).To(gomega.BeTrue(), "expected more than one docker-host to become ready")
	gomega.ExpectWithOffset(1, peakActive).To(gomega.HaveKey(1), "expected builds to run on a single docker-host")
	for ready, peak := range peakActive {
		gomega.ExpectWithOffset(1, peak).To(gomega.BeNumerically("<=", qosTotalBuilds*ready),
			fmt.Sprintf("builds exceeded the qos limit with %d ready docker-hosts", ready))
	}
	// with a single docker-host the queue should be held at exactly the configured limit
	gomega.ExpectWithOffset(1, peakActive[1]).To(gomega.Equal(qosTotalBuilds),
		"expected the qos limit to be reached with a single ready docker-host")
	// with all docker-hosts ready the limit should be close to the fully scaled limit, this is below the peaks
	// seen in practice (14 of a possible 15) to leave room for builds finishing before the last ones start
	gomega.ExpectWithOffset(1, peakActive).To(gomega.HaveKey(3), "expected builds to run with all docker-hosts ready")
	gomega.ExpectWithOffset(1, peakActive[3]).To(gomega.BeNumerically(">=", 12),
		"expected the qos limit to scale with all docker-hosts ready")
	// once more docker-hosts are ready, the limit should rise above the single docker-host limit
	maxPeak := 0
	for ready, peak := range peakActive {
		if ready > 1 && peak > maxPeak {
			maxPeak = peak
		}
	}
	gomega.ExpectWithOffset(1, maxPeak).To(gomega.BeNumerically(">", qosTotalBuilds),
		"expected more builds to run once additional docker-hosts were ready")

	ginkgo.By("validating that the LagoonDockerHost was scaled up from a single docker-host")
	logs, err = controllerLogs(namespace)
	gomega.ExpectWithOffset(1, err).NotTo(gomega.HaveOccurred())
	gomega.ExpectWithOffset(1, logs).To(gomega.ContainSubstring(fmt.Sprintf("Scaled lagoondockerhost %s from 1 to", dockerHostName)))

	ginkgo.By("validating that the LagoonDockerHost returns to minReplicas once idle")
	verifyScaledDown := func() error {
		replicas, err := dockerHostField("{.spec.replicas}")
		if err != nil {
			return err
		}
		if replicas != "1" {
			return fmt.Errorf("lagoondockerhost has %s replicas, expected 1", replicas)
		}
		return nil
	}
	gomega.EventuallyWithOffset(1, verifyScaledDown, duration, interval).Should(gomega.Succeed())

	ginkgo.By("restoring the docker-host pool size")
	cmd = exec.Command(utils.Kubectl(), "-n", "lagoon", "patch", "lagoondockerhost", dockerHostName,
		"--type=merge", "-p", `{"spec":{"minReplicas":3,"replicas":3}}`)
	_, err = utils.Run(cmd)
	gomega.ExpectWithOffset(1, err).NotTo(gomega.HaveOccurred())
	waitForDockerHostReady("3", duration, interval)
}

func controllerLogs(namespace string) (string, error) {
	cmd := exec.Command(utils.Kubectl(), "logs", "-l", "control-plane=controller-manager", "-c", "manager", "-n", namespace, "--tail=-1")
	out, err := utils.Run(cmd)
	return string(out), err
}

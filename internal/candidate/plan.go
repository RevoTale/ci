// Package candidate passes one credential-free build decision between isolated steps.
package candidate

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
)

const path = ".uci/build.json"

var errPlan = errors.New("invalid candidate build decision")

// Plan is scoped to one attempt. An empty Digest explicitly requests a build.
type Plan struct {
	Repo     string `json:"repo"`
	Commit   string `json:"commit"`
	Pipeline string `json:"pipeline"`
	Attempt  string `json:"attempt"`
	Image    string `json:"image"`
	Digest   string `json:"digest"`
}

func current(image, digest string) Plan {
	return Plan{Repo: os.Getenv("CI_REPO"), Commit: os.Getenv("CI_COMMIT_SHA"),
		Pipeline: os.Getenv("CI_PIPELINE_NUMBER"), Attempt: os.Getenv("CI_PIPELINE_RERUNS"), Image: image, Digest: digest}
}

// Write never overwrites a decision already present in the checkout.
func Write(image, digest string) error {
	plan := current(image, digest)
	if !plan.valid() {
		return errPlan
	}

	const mode = 0o600

	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
	if err != nil {
		return fmt.Errorf("create build decision: %w", err)
	}

	if err = errors.Join(json.NewEncoder(file).Encode(plan), file.Close()); err != nil {
		return fmt.Errorf("save build decision: %w", err)
	}

	return nil
}

// Read rejects missing and stale decisions. Only the staging step can accept a
// reuse decision after checking the digest against the protected store again.
func Read(image string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read build decision: %w", err)
	}

	var plan Plan
	if err = json.Unmarshal(raw, &plan); err != nil || !plan.valid() || plan != current(image, plan.Digest) {
		return "", errPlan
	}

	return plan.Digest, nil
}

func (plan Plan) valid() bool {
	base := os.Getenv("CI_REPO_DEFAULT_BRANCH")

	return os.Getenv("CI_PIPELINE_EVENT") == "push" && base != "" &&
		os.Getenv("CI_COMMIT_BRANCH") == "next-release/"+base &&
		plan.Image != "" && plan.Repo != "" && plan.Pipeline != "" &&
		regexp.MustCompile("^[0-9a-f]{40}$").MatchString(plan.Commit) &&
		(plan.Digest == "" || regexp.MustCompile("^sha256:[0-9a-f]{64}$").MatchString(plan.Digest))
}

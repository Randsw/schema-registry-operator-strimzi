/*
Copyright 2025.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"errors"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// dependencyNotReadyRecheckInterval is how long Reconcile waits before
// retrying a dependency-not-ready condition (a missing KafkaUser, cluster CA
// secret or Kafka bootstrap listener). Returning a result with RequeueAfter
// instead of an error keeps these expected waits off the workqueue's
// exponential backoff, which would otherwise grow to many minutes between
// retries on an extended outage (H2). The interval is jittered like the other
// standing rechecks so many CRs do not retry on the same tick.
const dependencyNotReadyRecheckInterval = 30 * time.Second

// dependencyNotReadyError marks a transient wait on an external dependency
// (Strimzi CA/KafkaUser secrets, a Kafka listener address, or the KafkaUser
// itself). Reconcile records a Ready=False/DependencyNotReady status and
// schedules a bounded jittered requeue instead of returning an error.
type dependencyNotReadyError struct {
	cause error
}

func (e *dependencyNotReadyError) Error() string { return e.cause.Error() }

func (e *dependencyNotReadyError) Unwrap() error { return e.cause }

func newDependencyNotReadyError(format string, args ...any) error {
	return &dependencyNotReadyError{cause: fmt.Errorf(format, args...)}
}

func isDependencyNotReady(err error) bool {
	var target *dependencyNotReadyError
	return errors.As(err, &target)
}

// invalidSpecError marks a permanent user-configuration error discovered
// during reconciliation (for example an auth-type mismatch between the CR
// security protocol and the referenced KafkaUser). Reconcile routes it through
// the terminal InvalidSpec status path instead of returning an error and
// backing off forever (M7).
type invalidSpecError struct {
	reason  string
	message string
}

func (e *invalidSpecError) Error() string { return e.message }

func newInvalidSpecError(reason, format string, args ...any) error {
	return &invalidSpecError{reason: reason, message: fmt.Sprintf(format, args...)}
}

// invalidSpecErrorDetails reports the InvalidSpec reason and whether err is a
// typed invalid-spec error (walking wrapped errors).
func invalidSpecErrorDetails(err error) (string, bool) {
	var target *invalidSpecError
	if errors.As(err, &target) {
		return target.reason, true
	}
	return "", false
}

// dependencyIfNotFound converts a Kubernetes NotFound into a
// dependencyNotReadyError with a clear waiting message, leaving any other
// error unchanged.
func dependencyIfNotFound(err error, format string, args ...any) error {
	if err == nil || !apierrors.IsNotFound(err) {
		return err
	}
	return newDependencyNotReadyError(format, args...)
}

/*
Copyright paskal.maksim@gmail.com
Licensed under the Apache License, Version 2.0 (the "License")
you may not use this file except in compliance with the License.
You may obtain a copy of the License at
http://www.apache.org/licenses/LICENSE-2.0
Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/
package types

import (
	"errors"
	"strings"
)

var (
	errIDNotCorrect           = errors.New("ID not correct")
	errContainerInvalidFormat = errors.New("container must contains <pod>:<container>")
)

const (
	namespaceArrayItemCount = 2
	namespaceArraySplitter  = ":"
	containerArrayItemCount = 2
	containerArraySplitter  = ":"
)

type Event string

const (
	// user start environment.
	EventStart Event = "start"
	// user stops environment.
	EventStop Event = "stop"
	// environment will be scaled down.
	EventPrestop Event = "prestop"
	// user reschedule scaledown environment.
	EventScaledownDelayed Event = "scaledown-delayed"
	// user start of environment failed (for example database was not started),
	// message reason contains the error.
	EventStartFailed Event = "start-failed"
)

type WebhookMessage struct {
	Event      Event
	Name       string
	Cluster    string
	Namespace  string
	Reason     string
	Properties map[string]string
}

type IDInfo struct {
	Cluster   string
	Namespace string
}

func NewIDInfo(id string) (*IDInfo, error) {
	data := strings.Split(id, namespaceArraySplitter)

	if len(data) != namespaceArrayItemCount {
		return nil, errIDNotCorrect
	}

	return &IDInfo{Cluster: data[0], Namespace: data[1]}, nil
}

type ContainerInfo struct {
	PodName       string
	ContainerName string
}

func NewContainerInfo(container string) (*ContainerInfo, error) {
	containerData := strings.Split(container, containerArraySplitter)
	if len(containerData) != containerArrayItemCount {
		return nil, errContainerInvalidFormat
	}

	return &ContainerInfo{
		PodName:       containerData[0],
		ContainerName: containerData[1],
	}, nil
}

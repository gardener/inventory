// SPDX-FileCopyrightText: Contributors to the Gardener project
//
// SPDX-License-Identifier: Apache-2.0

package tasks

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/hibiken/asynq"
	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/pager"

	asynqclient "github.com/gardener/inventory/pkg/clients/asynq"
	"github.com/gardener/inventory/pkg/clients/db"
	gardenerclient "github.com/gardener/inventory/pkg/clients/gardener"
	"github.com/gardener/inventory/pkg/gardener/constants"
	"github.com/gardener/inventory/pkg/gardener/models"
	gutils "github.com/gardener/inventory/pkg/gardener/utils"
	"github.com/gardener/inventory/pkg/metrics"
	asynqutils "github.com/gardener/inventory/pkg/utils/asynq"
)

const (
	// TaskCollectShootNodes is the name of the task for collecting the worker
	// nodes from the data-plane of a Gardener Shoot cluster.
	TaskCollectShootNodes = "g:task:collect-shoot-nodes"

	// machineNameLabelKey is the label which machine-controller-manager sets
	// on a worker node, pointing back to the name of the Machine object
	// backing it.
	machineNameLabelKey = "node.gardener.cloud/machine-name"
)

// CollectShootNodesPayload is the payload, which is used for collecting the
// worker nodes from the data-plane of a Gardener Shoot cluster.
type CollectShootNodesPayload struct {
	// ProjectName specifies the name of the project which owns the shoot.
	ProjectName string `json:"project_name" yaml:"project_name"`

	// ProjectNamespace specifies the namespace associated with the project,
	// which follows the `garden-<project_name>' convention.
	ProjectNamespace string `json:"project_namespace" yaml:"project_namespace"`

	// ShootName specifies the name of the shoot from which to collect worker
	// nodes.
	ShootName string `json:"shoot_name" yaml:"shoot_name"`

	// TechnicalID specifies the technical id of the shoot, which is used to
	// relate the collected nodes with the respective shoot cluster.
	TechnicalID string `json:"technical_id" yaml:"technical_id"`
}

// NewCollectShootNodesTask creates a new [asynq.Task] for collecting Gardener
// Shoot worker nodes, without specifying a payload.
func NewCollectShootNodesTask() *asynq.Task {
	return asynq.NewTask(TaskCollectShootNodes, nil)
}

// HandleCollectShootNodesTask is the handler for collecting Gardener Shoot
// worker nodes.
func HandleCollectShootNodesTask(ctx context.Context, t *asynq.Task) error {
	// If we were called without a payload, then we enqueue tasks for
	// collecting worker nodes from all known Gardener Shoot clusters.
	data := t.Payload()
	if data == nil {
		return enqueueCollectShootNodes(ctx)
	}

	var payload CollectShootNodesPayload
	if err := asynqutils.Unmarshal(data, &payload); err != nil {
		return asynqutils.SkipRetry(err)
	}

	if payload.ShootName == "" {
		return asynqutils.SkipRetry(ErrNoShootName)
	}

	if payload.ProjectNamespace == "" {
		return asynqutils.SkipRetry(ErrNoProjectNamespace)
	}

	if payload.TechnicalID == "" {
		return asynqutils.SkipRetry(ErrNoTechnicalID)
	}

	return collectShootNodes(ctx, payload)
}

// enqueueCollectShootNodes enqueues tasks for collecting the worker nodes from
// all known Gardener Shoot clusters.
func enqueueCollectShootNodes(ctx context.Context) error {
	shoots, err := gutils.GetShootsFromDB(ctx)
	if err != nil {
		return fmt.Errorf("failed to get shoots from db: %w", err)
	}

	logger := asynqutils.GetLogger(ctx)
	queue := asynqutils.GetQueueName(ctx)

	// Create a task for each known shoot cluster
	for _, s := range shoots {
		// Hibernated shoots have no running control-plane, so there are no
		// worker nodes to collect.
		if s.IsHibernated {
			continue
		}

		// Shoots without a technical id cannot be related to their nodes.
		if s.TechnicalID == "" {
			continue
		}

		payload := CollectShootNodesPayload{
			ProjectName:      s.ProjectName,
			ProjectNamespace: s.Namespace,
			ShootName:        s.Name,
			TechnicalID:      s.TechnicalID,
		}
		data, err := json.Marshal(payload)
		if err != nil {
			logger.Error(
				"failed to marshal payload for Gardener Shoot Nodes",
				"shoot", s.Name,
				"project", s.ProjectName,
				"reason", err,
			)

			continue
		}

		task := asynq.NewTask(TaskCollectShootNodes, data)
		info, err := asynqclient.Client.Enqueue(task, asynq.Queue(queue))
		if err != nil {
			logger.Error(
				"failed to enqueue task",
				"type", task.Type(),
				"shoot", s.Name,
				"project", s.ProjectName,
				"reason", err,
			)

			continue
		}

		logger.Info(
			"enqueued task",
			"type", task.Type(),
			"id", info.ID,
			"queue", info.Queue,
			"shoot", s.Name,
			"project", s.ProjectName,
		)
	}

	return nil
}

// collectShootNodes collects the worker nodes from the data-plane of the Shoot
// cluster specified in the payload.
func collectShootNodes(ctx context.Context, payload CollectShootNodesPayload) error {
	logger := asynqutils.GetLogger(ctx)
	if !gardenerclient.IsDefaultClientSet() {
		logger.Warn("gardener client not configured")

		return nil
	}

	var count int64
	defer func() {
		metric := prometheus.MustNewConstMetric(
			shootNodesDesc,
			prometheus.GaugeValue,
			float64(count),
			payload.ShootName,
		)
		key := metrics.Key(TaskCollectShootNodes, payload.ShootName)
		metrics.DefaultCollector.AddMetric(key, metric)
	}()

	logger.Info(
		"collecting Gardener shoot nodes",
		"shoot", payload.ShootName,
		"project", payload.ProjectName,
	)
	client, err := gardenerclient.DefaultClient.ShootClient(ctx, payload.ProjectNamespace, payload.ShootName)
	if err != nil {
		return asynqutils.SkipRetry(
			fmt.Errorf("cannot get shoot client for %s/%s: %s", payload.ProjectNamespace, payload.ShootName, err),
		)
	}

	nodes := make([]models.ShootNode, 0)
	p := pager.New(
		pager.SimplePageFunc(func(opts metav1.ListOptions) (runtime.Object, error) {
			return client.CoreV1().Nodes().List(ctx, opts)
		}),
	)
	opts := metav1.ListOptions{Limit: constants.PageSize}
	err = p.EachListItem(ctx, opts, func(obj runtime.Object) error {
		n, ok := obj.(*corev1.Node)
		if !ok {
			return fmt.Errorf("unexpected object type: %T", obj)
		}
		item := models.ShootNode{
			Name:              n.Name,
			Namespace:         payload.TechnicalID,
			ProviderID:        n.Spec.ProviderID,
			MachineName:       n.Labels[machineNameLabelKey],
			ProjectName:       payload.ProjectName,
			CreationTimestamp: n.CreationTimestamp.Time,
		}
		nodes = append(nodes, item)

		return nil
	})

	if err != nil {
		return fmt.Errorf("could not list nodes for shoot %s/%s: %w", payload.ProjectNamespace, payload.ShootName, err)
	}

	if len(nodes) == 0 {
		return nil
	}

	out, err := db.DB.NewInsert().
		Model(&nodes).
		On("CONFLICT (name, namespace) DO UPDATE").
		Set("provider_id = EXCLUDED.provider_id").
		Set("machine_name = EXCLUDED.machine_name").
		Set("project_name = EXCLUDED.project_name").
		Set("creation_timestamp = EXCLUDED.creation_timestamp").
		Set("updated_at = EXCLUDED.updated_at").
		Returning("id").
		Exec(ctx)

	if err != nil {
		logger.Error(
			"could not insert gardener shoot nodes into db",
			"shoot", payload.ShootName,
			"project", payload.ProjectName,
			"reason", err,
		)

		return err
	}

	count, err = out.RowsAffected()
	if err != nil {
		return err
	}

	logger.Info(
		"populated gardener shoot nodes",
		"shoot", payload.ShootName,
		"project", payload.ProjectName,
		"count", count,
	)

	return nil
}

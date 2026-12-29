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
package aws

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"
	"github.com/aws/aws-sdk-go-v2/service/resourcegroupstaggingapi"
	rgtypes "github.com/aws/aws-sdk-go-v2/service/resourcegroupstaggingapi/types"
	"github.com/aws/smithy-go"
	"github.com/maksim-paskal/kubernetes-manager/pkg/client"
	"github.com/maksim-paskal/kubernetes-manager/pkg/config"
	"github.com/maksim-paskal/kubernetes-manager/pkg/telemetry"
	"github.com/maksim-paskal/kubernetes-manager/pkg/types"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	statusAvailable                                    = "available"
	statusStopped                                      = "stopped"
	statusStopping                                     = "stopping"
	statusInaccessibleEncryptionCredentialsRecoverable = "inaccessible-encryption-credentials-recoverable"
)

const (
	// delay between attempts to start resource when AWS can not start it right now.
	startRetryDelay = 20 * time.Second
	// max time to wait for AWS capacity, it must be less than the timeout of start operation.
	startRetryMaxDuration = 4 * time.Minute

	errCodeInsufficientInstanceCapacity = "InsufficientInstanceCapacity"
	// instance can not be started because it is still stopping.
	errCodeIncorrectInstanceState = "IncorrectInstanceState"
)

var errNoResources = errors.New("no instances or databases found by tags")

// retryPolicy defines how long and how often to retry the start of resource.
type retryPolicy struct {
	Delay       time.Duration
	MaxDuration time.Duration
}

var defaultRetryPolicy = retryPolicy{Delay: startRetryDelay, MaxDuration: startRetryMaxDuration}

type providerConfig struct {
	AccessKeyID     string
	AccessSecretKey string
	Region          string
}

type Provider struct {
	config    providerConfig
	awsConfig aws.Config
	condition config.WebHook
	message   types.WebhookMessage
}

func (provider *Provider) Init(condition config.WebHook, message types.WebhookMessage) error {
	var err error

	configBytes, err := json.Marshal(condition.Config)
	if err != nil {
		return errors.Wrap(err, "invalid condition config")
	}

	err = json.Unmarshal(configBytes, &provider.config)
	if err != nil {
		return errors.Wrap(err, "invalid config")
	}

	provider.condition = condition
	provider.message = message

	if len(provider.config.Region) == 0 {
		provider.config.Region = os.Getenv("AWS_REGION")
	}

	loadOptions := []func(*awsconfig.LoadOptions) error{
		awsconfig.WithRegion(provider.config.Region),
	}

	if len(provider.config.AccessKeyID) > 0 && len(provider.config.AccessSecretKey) > 0 {
		loadOptions = append(loadOptions, awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(
				provider.config.AccessKeyID,
				provider.config.AccessSecretKey,
				"",
			),
		))
	}

	provider.awsConfig, err = awsconfig.LoadDefaultConfig(context.Background(), loadOptions...)
	if err != nil {
		return errors.Wrap(err, "error while creating aws config")
	}

	return nil
}

func (provider *Provider) validEvent() bool {
	switch provider.message.Event { //nolint:exhaustive
	case types.EventStart:
		return true
	case types.EventStop:
		return true
	default:
		return false
	}
}

func (provider *Provider) Process(ctx context.Context) error {
	ctx, span := telemetry.Start(ctx, "webhook.aws.Process")
	defer span.End()

	if !provider.validEvent() {
		log.Warn("this event not supported")

		return nil
	}

	type processResult struct {
		found int
		err   error
	}

	processInstances := make(chan processResult, 1)
	processDatabases := make(chan processResult, 1)

	go func() {
		found, err := provider.processInstances(ctx)
		processInstances <- processResult{found: found, err: err}
	}()

	go func() {
		found, err := provider.processDatabases(ctx)
		processDatabases <- processResult{found: found, err: err}
	}()

	errs := make([]error, 0, 3) //nolint:mnd
	found := 0

	instancesResult := <-processInstances
	if instancesResult.err != nil {
		errs = append(errs, errors.Wrap(instancesResult.err, "instances"))
	}

	found += instancesResult.found

	databasesResult := <-processDatabases
	if databasesResult.err != nil {
		errs = append(errs, errors.Wrap(databasesResult.err, "databases"))
	}

	found += databasesResult.found

	// namespace can have only instances or only databases, but if nothing was found
	// (for example tags are not valid) nothing is managed
	if found == 0 && len(errs) == 0 {
		errs = append(errs, errNoResources)
	}

	// join errors with new line to have readable message
	return stderrors.Join(errs...)
}

// ec2Client is a subset of ec2.Client used to start and stop instances.
type ec2Client interface {
	StartInstances(ctx context.Context, params *ec2.StartInstancesInput, optFns ...func(*ec2.Options)) (*ec2.StartInstancesOutput, error)
	StopInstances(ctx context.Context, params *ec2.StopInstancesInput, optFns ...func(*ec2.Options)) (*ec2.StopInstancesOutput, error)
}

// processInstances starts or stops instances, returns count of found instances.
func (provider *Provider) processInstances(ctx context.Context) (int, error) {
	ctx, span := telemetry.Start(ctx, "webhook.aws.processInstances")
	defer span.End()

	svc := ec2.NewFromConfig(provider.awsConfig)

	params := &ec2.DescribeInstancesInput{
		Filters: []ec2types.Filter{
			{
				Name: aws.String("tag:" + config.TagCluster),
				Values: []string{
					provider.message.Cluster,
				},
			},
			{
				Name: aws.String("tag:" + config.TagNamespace),
				Values: []string{
					provider.message.Namespace,
				},
			},
		},
	}

	log.Debug(params)

	resp, err := svc.DescribeInstances(ctx, params)
	if err != nil {
		return 0, errors.Wrap(err, "error while getting instances")
	}

	instances := make([]string, 0)

	for _, reservations := range resp.Reservations {
		for _, instance := range reservations.Instances {
			// exclude terminated instances
			if instance.State.Name != ec2types.InstanceStateNameShuttingDown && instance.State.Name != ec2types.InstanceStateNameTerminated {
				instances = append(instances, aws.ToString(instance.InstanceId))
			}
		}
	}

	// namespace may have only databases, it is not an error (Process checks that something was found)
	if len(instances) == 0 {
		log.Debug("instances not found")

		return 0, nil
	}

	switch provider.message.Event { //nolint:exhaustive
	case types.EventStart:
		err = startInstances(ctx, svc, instances, defaultRetryPolicy, provider.startIsStillWanted)
	case types.EventStop:
		_, err = svc.StopInstances(ctx, &ec2.StopInstancesInput{
			DryRun:      new(false),
			InstanceIds: instances,
		})
		if err != nil {
			err = errors.Wrap(err, "error while stopping instances")
		}
	default:
		log.Warn("unknown event " + provider.message.Event)
	}

	return len(instances), err
}

// isRetryableInstanceError returns true if instances can be started later:
// AWS has no capacity now or the previous stop is not finished yet.
func isRetryableInstanceError(code string) bool {
	return code == errCodeInsufficientInstanceCapacity || code == errCodeIncorrectInstanceState
}

// startInstances starts instances and retries while AWS can not start them right now.
func startInstances(ctx context.Context, svc ec2Client, instances []string, policy retryPolicy, stillWanted func(context.Context) bool) error {
	return retryUntilDone(ctx, "instances", policy, stillWanted, func(ctx context.Context) (string, error) {
		_, err := svc.StartInstances(ctx, &ec2.StartInstancesInput{
			DryRun:      new(false),
			InstanceIds: instances,
		})
		if err != nil {
			var apiErr smithy.APIError
			if errors.As(err, &apiErr) && isRetryableInstanceError(apiErr.ErrorCode()) {
				return err.Error(), nil
			}

			return "", errors.Wrap(err, "error while starting instances")
		}

		return "", nil
	})
}

// number of consecutive checks that must say "not wanted" to stop retries,
// one check can be wrong while the namespace is still scaling up after the start request.
const pausedChecksToStopRetries = 2

// retryUntilDone calls attempt until it returns empty retry reason or error.
// Not empty retry reason means that attempt must be repeated later (for example AWS has no capacity now).
// Retries are stopped by ctx, by policy.MaxDuration and when stillWanted returns false
// several times in a row (for example environment was paused while waiting for capacity).
func retryUntilDone(
	ctx context.Context,
	name string,
	policy retryPolicy,
	stillWanted func(context.Context) bool,
	attempt func(context.Context) (string, error),
) error {
	ctx, cancel := context.WithTimeout(ctx, policy.MaxDuration)
	defer cancel()

	log := log.WithField("resource", name)

	// reason of the previous attempt
	lastReason := ""

	for attemptNumber := 1; ; attemptNumber++ {
		retryReason, err := attempt(ctx)
		if err != nil {
			// time is over during the attempt, the reason why we were waiting is more useful than "context deadline exceeded"
			if ctx.Err() != nil && len(lastReason) > 0 {
				return errors.Wrap(stderrors.Join(err, errors.New(lastReason)), "not started")
			}

			return err
		}

		if len(retryReason) == 0 {
			return nil
		}

		lastReason = retryReason

		log.Warnf("can not start now (attempt %d): %s, will retry in %s", attemptNumber, retryReason, policy.Delay)

		// wait before the next attempt, while the environment is not wanted nothing is started:
		// the check is repeated after the delay and the start is canceled when it fails several times in a row
		notWanted := 0

		for {
			select {
			case <-ctx.Done():
				return errors.Wrap(stderrors.Join(ctx.Err(), errors.New(retryReason)), "not started")
			case <-time.After(policy.Delay):
			}

			if stillWanted == nil || stillWanted(ctx) {
				break
			}

			notWanted++

			if notWanted >= pausedChecksToStopRetries {
				log.Warn("environment is paused, database start is canceled")

				return nil
			}
		}
	}
}

// startIsStillWanted checks that namespace is not paused after the start was requested:
// paused namespace has all deployments and statefulsets scaled to zero.
// It returns true if it is not possible to check.
func (provider *Provider) startIsStillWanted(ctx context.Context) bool {
	clientset, err := client.GetClientset(provider.message.Cluster)
	if err != nil {
		log.WithError(err).Warn("can not check namespace state")

		return true
	}

	namespace := provider.message.Namespace
	total := 0
	wanted := false

	check := func(replicas *int32) {
		total++

		// kubernetes default is 1 replica
		if replicas == nil || *replicas > 0 {
			wanted = true
		}
	}

	deployments, err := clientset.AppsV1().Deployments(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		log.WithError(err).Warn("can not list deployments")

		return true
	}

	for _, item := range deployments.Items {
		check(item.Spec.Replicas)
	}

	statefulSets, err := clientset.AppsV1().StatefulSets(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		log.WithError(err).Warn("can not list statefulsets")

		return true
	}

	for _, item := range statefulSets.Items {
		check(item.Spec.Replicas)
	}

	// no workloads - nothing to compare
	return total == 0 || wanted
}

// processDatabases starts or stops databases, returns count of found databases.
func (provider *Provider) processDatabases(ctx context.Context) (int, error) {
	ctx, span := telemetry.Start(ctx, "webhook.aws.processDatabases")
	defer span.End()

	resources := resourcegroupstaggingapi.NewFromConfig(provider.awsConfig)

	// list databases by tags, rds.DescribeDBInstances do not use tags for filtering
	dbs, err := resources.GetResources(ctx, &resourcegroupstaggingapi.GetResourcesInput{
		ResourceTypeFilters: []string{"rds:db"},
		TagFilters: []rgtypes.TagFilter{
			{
				Key:    aws.String(config.TagCluster),
				Values: []string{provider.message.Cluster},
			},
			{
				Key:    aws.String(config.TagNamespace),
				Values: []string{provider.message.Namespace},
			},
		},
	})
	if err != nil {
		return 0, errors.Wrap(err, "error getting resources databases")
	}

	svc := rds.NewFromConfig(provider.awsConfig)

	// process all databases in parallel, one failed (or waiting for capacity) database
	// must not block or skip the others
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)

	for _, resource := range dbs.ResourceTagMappingList {
		wg.Add(1)

		go func(arn *string) {
			defer wg.Done()

			err := provider.processDatabase(ctx, svc, arn)
			if err != nil {
				mu.Lock()
				defer mu.Unlock()

				// use database name in errors, arn contains account id
				errs = append(errs, errors.Wrap(err, databaseName(arn)))
			}
		}(resource.ResourceARN)
	}

	wg.Wait()

	return len(dbs.ResourceTagMappingList), stderrors.Join(errs...)
}

// databaseName returns database identifier from arn, arn:aws:rds:region:account:db:name.
func databaseName(arn *string) string {
	value := aws.ToString(arn)

	return value[strings.LastIndex(value, ":")+1:]
}

// rdsClient is a subset of rds.Client used to start and stop databases.
type rdsClient interface {
	DescribeDBInstances(ctx context.Context, params *rds.DescribeDBInstancesInput, optFns ...func(*rds.Options)) (*rds.DescribeDBInstancesOutput, error)
	StartDBInstance(ctx context.Context, params *rds.StartDBInstanceInput, optFns ...func(*rds.Options)) (*rds.StartDBInstanceOutput, error)
	StopDBInstance(ctx context.Context, params *rds.StopDBInstanceInput, optFns ...func(*rds.Options)) (*rds.StopDBInstanceOutput, error)
}

// processDatabase starts or stops one database.
func (provider *Provider) processDatabase(ctx context.Context, svc rdsClient, arn *string) error {
	switch provider.message.Event { //nolint:exhaustive
	case types.EventStart:
		return startDatabase(ctx, svc, arn, defaultRetryPolicy, provider.startIsStillWanted)
	case types.EventStop:
		return stopDatabase(ctx, svc, arn)
	default:
		log.Warn("unknown event " + provider.message.Event)

		return nil
	}
}

func stopDatabase(ctx context.Context, svc rdsClient, arn *string) error {
	database, err := svc.DescribeDBInstances(ctx, &rds.DescribeDBInstancesInput{
		DBInstanceIdentifier: arn,
	})
	if err != nil {
		return errors.Wrap(err, "error getting database")
	}

	if len(database.DBInstances) == 0 {
		return errors.New("database not found")
	}

	status := aws.ToString(database.DBInstances[0].DBInstanceStatus)

	// stop instance only if it is available
	if status != statusAvailable {
		log.WithField("database", databaseName(arn)).Warn("database has invalid status=" + status + " to stop")

		return nil
	}

	result, err := svc.StopDBInstance(ctx, &rds.StopDBInstanceInput{
		DBInstanceIdentifier: database.DBInstances[0].DBInstanceIdentifier,
	})
	if err != nil {
		return errors.Wrap(err, "error while stopping database")
	}

	log.Debug(result)

	return nil
}

// startDatabase starts database and retries while AWS can not start it right now:
//   - InsufficientDBInstanceCapacity - AWS has no free capacity for the instance class in the availability zone,
//     it is usually temporary.
//   - database is still stopping, it can be started only after it is stopped.
func startDatabase(ctx context.Context, svc rdsClient, arn *string, policy retryPolicy, stillWanted func(context.Context) bool) error {
	return retryUntilDone(ctx, databaseName(arn), policy, stillWanted, func(ctx context.Context) (string, error) {
		return tryStartDatabase(ctx, svc, arn)
	})
}

// isBrokenDatabaseStatus returns true for statuses that mean the database will not be available without manual actions.
func isBrokenDatabaseStatus(status string) bool {
	switch status {
	case "failed", "storage-full", "restore-error", "inaccessible-encryption-credentials":
		return true
	default:
		return strings.HasPrefix(status, "incompatible-")
	}
}

// tryStartDatabase makes one attempt to start database, returns not empty retryReason if attempt must be repeated later.
func tryStartDatabase(ctx context.Context, svc rdsClient, arn *string) (string, error) {
	database, err := svc.DescribeDBInstances(ctx, &rds.DescribeDBInstancesInput{
		DBInstanceIdentifier: arn,
	})
	if err != nil {
		return "", errors.Wrap(err, "error getting database")
	}

	if len(database.DBInstances) == 0 {
		return "", errors.New("database not found")
	}

	status := aws.ToString(database.DBInstances[0].DBInstanceStatus)

	switch status {
	case statusStopped, statusInaccessibleEncryptionCredentialsRecoverable:
		// start instance only if it is stopped or inaccessible-encryption-credentials-recoverable
	case statusStopping:
		// previous stop is not finished, wait for it
		return "database is stopping", nil
	default:
		if isBrokenDatabaseStatus(status) {
			return "", errors.Errorf("database has status %s and can not be started", status)
		}

		// available, starting, backing-up, ... - database is started or is starting now
		log.WithField("database", databaseName(arn)).Warn("database has invalid status=" + status + " to start")

		return "", nil
	}

	result, err := svc.StartDBInstance(ctx, &rds.StartDBInstanceInput{
		DBInstanceIdentifier: database.DBInstances[0].DBInstanceIdentifier,
	})
	if err != nil {
		var capacityErr *rdstypes.InsufficientDBInstanceCapacityFault
		if errors.As(err, &capacityErr) {
			return capacityErr.Error(), nil
		}

		return "", errors.Wrap(err, "error while starting database")
	}

	log.Debug(result)

	return "", nil
}

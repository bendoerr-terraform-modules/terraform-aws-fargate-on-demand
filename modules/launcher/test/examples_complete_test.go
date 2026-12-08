package test

import (
	"context"
	"fmt"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	"github.com/gruntwork-io/terratest/modules/random"
	"github.com/gruntwork-io/terratest/modules/retry"
	"github.com/gruntwork-io/terratest/modules/terraform"
	test_structure "github.com/gruntwork-io/terratest/modules/test-structure"
	"github.com/kr/pretty"
	"testing"
	"time"
)

func TestDefaults(t *testing.T) {
	ctx := context.Background()
	t.Parallel()

	rootFolder := "../"
	terraformFolderRelativeToRoot := "examples/complete"

	tempTestFolder := test_structure.CopyTerraformFolderToTemp(t, rootFolder, terraformFolderRelativeToRoot)

	rndns := random.UniqueID()

	terraformOptions := &terraform.Options{
		// The path to where our Terraform code is located
		TerraformDir: tempTestFolder,
		Upgrade:      false,
		Vars: map[string]interface{}{
			"namespace": rndns,
		},
	}

	// At the end of the test, run `terraform destroy` to clean up any resources that were created
	defer terraform.DestroyContext(t, ctx, terraformOptions)

	// This will run `terraform init` and `terraform apply` and fail the test if there are any errors
	terraform.InitAndApplyContext(t, ctx, terraformOptions)

	// AWS Session
	cfg, err := config.LoadDefaultConfig(
		context.TODO(),
		config.WithRegion("us-east-1"),
	)

	if err != nil {
		t.Fatal(err)
	}

	_, _ = pretty.Print(terraform.OutputAllContext(t, ctx, terraformOptions))

	ecsClusterName := terraform.OutputContext(t, ctx, terraformOptions, "ecs_cluster")
	ecsServiceName := terraform.OutputContext(t, ctx, terraformOptions, "ecs_service")
	logGroupName := terraform.OutputContext(t, ctx, terraformOptions, "log_group")
	logStreamName := random.UniqueID()

	ecsSvc := ecs.NewFromConfig(cfg)
	descSvcs, err := ecsSvc.DescribeServices(context.TODO(), &ecs.DescribeServicesInput{
		Services: []string{ecsServiceName},
		Cluster:  &ecsClusterName,
	})

	if err != nil {
		t.Fatal(err)
	}

	_, _ = pretty.Print(descSvcs.Services)

	if len(descSvcs.Services) == 0 {
		t.Fatal("ECS service not found: ", ecsServiceName)
	}

	if descSvcs.Services[0].DesiredCount != 0 {
		t.Fatal("service already has desired count greater than zero: ", descSvcs.Services[0].DesiredCount)
	}

	cwSvc := cloudwatchlogs.NewFromConfig(cfg)
	s := "Trigger Message"
	n := time.Now().UnixMilli()

	_, err = cwSvc.CreateLogStream(context.TODO(), &cloudwatchlogs.CreateLogStreamInput{
		LogGroupName:  &logGroupName,
		LogStreamName: &logStreamName,
	})

	if err != nil {
		t.Fatal(err)
	}

	outEvent, err := cwSvc.PutLogEvents(context.TODO(), &cloudwatchlogs.PutLogEventsInput{
		LogEvents: []types.InputLogEvent{{
			Message:   &s,
			Timestamp: &n,
		}},
		LogGroupName:  &logGroupName,
		LogStreamName: &logStreamName,
	})

	if err != nil {
		t.Fatal(err)
	}

	_, _ = pretty.Print(outEvent.RejectedLogEventsInfo)

	// Poll for the launcher to scale the ECS service to desired count 1 instead of a
	// fixed sleep: the CloudWatch Logs -> subscription filter -> launcher Lambda ->
	// ECS UpdateService chain occasionally takes longer than a flat 60s when the sandbox
	// account is busy. Retry up to 3 minutes, succeeding the moment the count reaches 1.
	fmt.Println("waiting for the launcher to scale the ECS service to desired count 1")
	retry.DoWithRetryContext(t, ctx, "wait for ECS service desired count to reach 1", 18, 10*time.Second, func() (string, error) {
		descSvcs, err = ecsSvc.DescribeServices(context.TODO(), &ecs.DescribeServicesInput{
			Services: []string{ecsServiceName},
			Cluster:  &ecsClusterName,
		})
		if err != nil {
			return "", err
		}
		if len(descSvcs.Services) == 0 {
			return "", fmt.Errorf("ECS service not found yet: %s", ecsServiceName)
		}
		if descSvcs.Services[0].DesiredCount != 1 {
			return "", fmt.Errorf("service does not have correct desired count yet, got: %d", descSvcs.Services[0].DesiredCount)
		}
		return "ECS service reached desired count 1", nil
	})

	_, _ = pretty.Print(descSvcs.Services)
}

func makediff(want, got interface{}) string {
	s := fmt.Sprintf("\nwant: %# v", pretty.Formatter(want))
	s = fmt.Sprintf("%s\ngot: %# v", s, pretty.Formatter(got))
	diffs := pretty.Diff(want, got)
	s = fmt.Sprintf("%s\ndifferences: ", s)
	for _, d := range diffs {
		s = fmt.Sprintf("%s\n  - %s", s, d)
	}
	return s
}

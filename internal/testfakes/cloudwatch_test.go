// Copyright 2026 Thiago Gonzaga
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package testfakes

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/clients"
)

var _ clients.CloudWatchAPI = (*FakeCloudWatch)(nil)

func TestFakeCloudWatch_GetMetricData_SingleAndRecorded(t *testing.T) {
	wantOut := &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{{Id: aws.String("m0")}},
	}
	cw := &FakeCloudWatch{GetOut: wantOut}
	in := &cloudwatch.GetMetricDataInput{MaxDatapoints: aws.Int32(10)}

	out, err := cw.GetMetricData(context.Background(), in)
	require.NoError(t, err)
	require.Equal(t, wantOut, out)
	require.Equal(t, in, cw.LastGetIn)
	require.Len(t, cw.AllIns, 1)
}

func TestFakeCloudWatch_GetMetricData_Sequenced(t *testing.T) {
	out0 := &cloudwatch.GetMetricDataOutput{NextToken: aws.String("tok")}
	err1 := errors.New("boom")
	cw := &FakeCloudWatch{
		GetOuts: []*cloudwatch.GetMetricDataOutput{out0, nil},
		GetErrs: []error{nil, err1},
	}

	got0, err := cw.GetMetricData(context.Background(), &cloudwatch.GetMetricDataInput{})
	require.NoError(t, err)
	require.Equal(t, out0, got0)

	got1, err := cw.GetMetricData(context.Background(), &cloudwatch.GetMetricDataInput{})
	require.ErrorIs(t, err, err1)
	require.Nil(t, got1)
	require.Len(t, cw.AllIns, 2)
}

func TestFakeCloudWatch_ContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	cw := &FakeCloudWatch{}
	_, err := cw.GetMetricData(ctx, &cloudwatch.GetMetricDataInput{})
	require.ErrorIs(t, err, context.Canceled)

	_, err = cw.DescribeAlarms(ctx, &cloudwatch.DescribeAlarmsInput{})
	require.ErrorIs(t, err, context.Canceled)
}

func TestFakeCloudWatch_DescribeAlarms(t *testing.T) {
	want := &cloudwatch.DescribeAlarmsOutput{}
	cw := &FakeCloudWatch{AlarmsOut: want}
	in := &cloudwatch.DescribeAlarmsInput{AlarmNames: []string{"high-cpu"}}

	out, err := cw.DescribeAlarms(context.Background(), in)
	require.NoError(t, err)
	require.Equal(t, want, out)
	require.Equal(t, in, cw.LastAlarms)
}

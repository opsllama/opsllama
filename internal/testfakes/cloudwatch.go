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
	"sync"

	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
)

// FakeCloudWatch is an input-recording test double for clients.CloudWatchAPI.
// It supports both single-response fields (GetOut/GetErr, AlarmsOut/AlarmsErr)
// and per-call response sequences (GetOuts/GetErrs), while recording the most
// recent and all received inputs for request-construction assertions.
type FakeCloudWatch struct {
	mu sync.Mutex

	GetOut    *cloudwatch.GetMetricDataOutput
	GetErr    error
	GetOuts   []*cloudwatch.GetMetricDataOutput
	GetErrs   []error
	LastGetIn *cloudwatch.GetMetricDataInput
	AllIns    []*cloudwatch.GetMetricDataInput
	callCount int

	AlarmsOut  *cloudwatch.DescribeAlarmsOutput
	AlarmsErr  error
	LastAlarms *cloudwatch.DescribeAlarmsInput
}

// GetMetricData records the incoming request and returns either the next
// configured sequenced response/error or the single GetOut/GetErr fields.
func (f *FakeCloudWatch) GetMetricData(ctx context.Context, in *cloudwatch.GetMetricDataInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.LastGetIn = in
	f.AllIns = append(f.AllIns, in)
	idx := f.callCount
	f.callCount++
	if len(f.GetOuts) > 0 || len(f.GetErrs) > 0 {
		var out *cloudwatch.GetMetricDataOutput
		var err error
		if idx < len(f.GetOuts) {
			out = f.GetOuts[idx]
		}
		if idx < len(f.GetErrs) {
			err = f.GetErrs[idx]
		}
		return out, err
	}
	return f.GetOut, f.GetErr
}

// DescribeAlarms records the incoming request and returns AlarmsOut/AlarmsErr.
func (f *FakeCloudWatch) DescribeAlarms(ctx context.Context, in *cloudwatch.DescribeAlarmsInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.DescribeAlarmsOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.LastAlarms = in
	return f.AlarmsOut, f.AlarmsErr
}

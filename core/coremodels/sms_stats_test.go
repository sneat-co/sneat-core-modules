package coremodels

import "testing"

func TestSmsStats_Validate(t *testing.T) {
	for _, tc := range []struct {
		stats   SmsStats
		wantErr bool
	}{
		{stats: SmsStats{SmsCount: 0, SmsCost: 0}, wantErr: false},
		{stats: SmsStats{SmsCount: 5, SmsCost: 1.25}, wantErr: false},
		{stats: SmsStats{SmsCount: -1, SmsCost: 0}, wantErr: true},
		{stats: SmsStats{SmsCount: 0, SmsCost: -0.5}, wantErr: true},
	} {
		err := tc.stats.Validate()
		if (err != nil) != tc.wantErr {
			t.Fatalf("SmsStats%+v.Validate() err=%v, wantErr=%v", tc.stats, err, tc.wantErr)
		}
	}
}

package claimserializer

import (
	"fmt"
	"strings"
	"testing"
	"time"

	claimdeserializer "github.com/transactrx/NCPDPSerDe/pkg/claimDeserializer"
	"github.com/transactrx/NCPDPSerDe/pkg/ncpdp"
	"github.com/transactrx/NCPDPSerDe/pkg/ncpdp/request"
	requestsegment "github.com/transactrx/NCPDPSerDe/pkg/ncpdp/request/requestSegment"
	"github.com/transactrx/NCPDPSerDe/pkg/ncpdp/response"
)

func Test_ClearedRepeatingFieldDropsItsCounter(t *testing.T) {
	for _, tc := range []struct {
		name  string
		codes func(codes []requestsegment.SubmissionClarificationCode) []requestsegment.SubmissionClarificationCode
	}{
		{"single DK cleared", func(codes []requestsegment.SubmissionClarificationCode) []requestsegment.SubmissionClarificationCode {
			return codes[:1]
		}},
		{"all DKs cleared", func(codes []requestsegment.SubmissionClarificationCode) []requestsegment.SubmissionClarificationCode {
			return codes
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			obj := request.Billing{}
			if err := claimdeserializer.DeserializeType(REQUEST_B1, &obj); err != nil {
				t.Fatal(err)
			}

			claim := &obj.Claims[0].Claim
			// Verify the data in the sample transaction before asserting the test.
			assertInt(t, "Submission clarification code count", claim.SubmissionClarificationCodeCount, 2)
			if len(claim.SubmissionClarificationCodes) != 2 {
				t.Fatalf("Submission clarification codes count mismatch. Wanted: 2   Got: %v", len(claim.SubmissionClarificationCodes))
			}
			assertString(t, "Submission clarification code[0]", claim.SubmissionClarificationCodes[0].Code, "20")
			assertString(t, "Submission clarification code[1]", claim.SubmissionClarificationCodes[1].Code, "21")

			claim.SubmissionClarificationCodes = tc.codes(claim.SubmissionClarificationCodes)
			for i := range claim.SubmissionClarificationCodes {
				claim.SubmissionClarificationCodes[i].Code = nil
			}

			for _, serialize := range []struct {
				name string
				run  func() (string, error)
			}{
				{"direct", func() (string, error) { return Serialize(&obj) }},
				{"via JSON", func() (string, error) { return jsonRoundTripSerialize(obj) }},
			} {
				serialized, err := serialize.run()
				if err != nil {
					t.Fatalf("%v serialization failed: %v", serialize.name, err)
				}

				assertFieldValues(t, serialized, "DK", nil)
				assertFieldValues(t, serialized, "NX", nil)
			}
		})
	}
}

func Test_ClearedRepeatingFieldKeepsSiblingsWithEmptyValues(t *testing.T) {
	obj := request.Billing{}
	if err := claimdeserializer.DeserializeType(REQUEST_B1, &obj); err != nil {
		t.Fatal(err)
	}

	claim := &obj.Claims[0].Claim
	// Verify the data in the sample transaction before asserting the test.
	assertInt(t, "Submission clarification code count", claim.SubmissionClarificationCodeCount, 2)
	if len(claim.SubmissionClarificationCodes) != 2 {
		t.Fatalf("Submission clarification codes count mismatch. Wanted: 2   Got: %v", len(claim.SubmissionClarificationCodes))
	}
	assertString(t, "Submission clarification code[0]", claim.SubmissionClarificationCodes[0].Code, "20")
	assertString(t, "Submission clarification code[1]", claim.SubmissionClarificationCodes[1].Code, "21")

	empty := ""
	claim.SubmissionClarificationCodes[0].Code = nil
	claim.SubmissionClarificationCodes[1].Code = &empty

	serialized, err := Serialize(&obj)
	if err != nil {
		t.Fatal(err)
	}

	assertFieldValues(t, serialized, "NX", []string{"1"})
	assertFieldValues(t, serialized, "DK", []string{""})
}

func Test_ClearedMiddleRepeatingItemRenumbersPositionCounters(t *testing.T) {
	obj := request.Billing{}
	if err := claimdeserializer.DeserializeType(REQUEST_B1, &obj); err != nil {
		t.Fatal(err)
	}

	items := obj.Claims[0].Dur.Items
	// Verify the data in the sample transaction before asserting the test.
	if len(items) != 3 {
		t.Fatalf("DUR item count mismatch. Wanted: 3   Got: %v", len(items))
	}
	for i, want := range []string{"TD", "HD", "DD"} {
		assertInt(t, fmt.Sprintf("DUR item[%d] counter", i), items[i].Counter, i+1)
		assertString(t, fmt.Sprintf("DUR item[%d] reason for service code", i), items[i].ReasonForServiceCode, want)
	}

	items[1] = requestsegment.DurItem{Counter: items[1].Counter}

	for _, serialize := range []struct {
		name string
		run  func() (string, error)
	}{
		{"direct", func() (string, error) { return Serialize(&obj) }},
		{"via JSON", func() (string, error) { return jsonRoundTripSerialize(obj) }},
	} {
		serialized, err := serialize.run()
		if err != nil {
			t.Fatalf("%v serialization failed: %v", serialize.name, err)
		}

		assertFieldValues(t, serialized, "7E", []string{"1", "2"})
		assertFieldValues(t, serialized, "E4", []string{"TD", "DD"})
	}
}

func Test_ClearedNestedCobRepeatingItems(t *testing.T) {
	fs := string(ncpdp.FIELD)

	// Replace the sample transaction's single-payer AM05 with two payers that
	// carry nested repeating fields; fail if the sample no longer holds the
	// AM05 being replaced.
	oldAM05 := "AM05" + fs + "4C1" + fs + "5C01" + fs + "6C03" + fs + "7C015581    " + fs + "E820231219" + fs + "HB1" + fs + "HC07" + fs + "DV0000000{" + fs + "5E02" + fs + "6E70 " + fs + "6EA5 "
	newAM05 := "AM05" + fs + "4C2" +
		fs + "5C01" + fs + "6C03" + fs + "7C01111" + fs + "E820231219" + fs + "HB2" + fs + "HC07" + fs + "DV0000100{" + fs + "HC08" + fs + "DV0000150{" + fs + "NR01" + fs + "NP06" + fs + "NQ0000050{" +
		fs + "5C02" + fs + "6C03" + fs + "7C02222" + fs + "E820231219" + fs + "HB1" + fs + "HC07" + fs + "DV0000200{" + fs + "NR01" + fs + "NP06" + fs + "NQ0000060{"

	raw := strings.Replace(REQUEST_B1, oldAM05, newAM05, 1)
	if raw == REQUEST_B1 {
		t.Fatal("AM05 replacement did not apply to REQUEST_B1 sample")
	}

	clearPayerOwnFields := func(payer *requestsegment.OtherPayer) {
		payer.CoverageType = nil
		payer.IdQualifier = nil
		payer.Id = nil
		payer.Date = nil
		payer.ControlNumber = nil
	}

	for _, tc := range []struct {
		name   string
		clear  func(payers []requestsegment.OtherPayer)
		wanted map[string][]string
	}{
		{
			name: "one of two amounts paid cleared renumbers that payer's HB",
			clear: func(payers []requestsegment.OtherPayer) {
				payers[0].OtherPayerAmountsPaid[0] = requestsegment.OtherPayerAmountPaid{}
			},
			wanted: map[string][]string{
				"4C": {"2"},
				"5C": {"01", "02"},
				"HB": {"1", "1"},
				"HC": {"08", "07"},
				"DV": {"150{", "200{"},
				"NR": {"1", "1"},
				"NQ": {"50{", "60{"},
			},
		},
		{
			name: "only amount paid cleared drops that payer's HB and keeps the payer",
			clear: func(payers []requestsegment.OtherPayer) {
				payers[1].OtherPayerAmountsPaid[0] = requestsegment.OtherPayerAmountPaid{}
			},
			wanted: map[string][]string{
				"4C": {"2"},
				"5C": {"01", "02"},
				"HB": {"2"},
				"HC": {"07", "08"},
				"DV": {"100{", "150{"},
				"NR": {"1", "1"},
				"NQ": {"50{", "60{"},
			},
		},
		{
			name: "all nested items cleared keeps a payer whose own fields are set",
			clear: func(payers []requestsegment.OtherPayer) {
				payers[1].OtherPayerAmountsPaid[0] = requestsegment.OtherPayerAmountPaid{}
				payers[1].OtherPayerPatientResponsibilityAmounts[0] = requestsegment.OtherPayerPatientResponsibility{}
			},
			wanted: map[string][]string{
				"4C": {"2"},
				"5C": {"01", "02"},
				"HB": {"2"},
				"HC": {"07", "08"},
				"DV": {"100{", "150{"},
				"NR": {"1"},
				"NQ": {"50{"},
			},
		},
		{
			name: "own fields cleared keeps a payer whose nested items are set",
			clear: func(payers []requestsegment.OtherPayer) {
				clearPayerOwnFields(&payers[0])
			},
			wanted: map[string][]string{
				"4C": {"2"},
				"5C": {"02"},
				"HB": {"2", "1"},
				"HC": {"07", "08", "07"},
				"DV": {"100{", "150{", "200{"},
				"NR": {"1", "1"},
				"NQ": {"50{", "60{"},
			},
		},
		{
			name: "own fields and every nested item cleared drops the payer and its counters",
			clear: func(payers []requestsegment.OtherPayer) {
				clearPayerOwnFields(&payers[0])
				for i := range payers[0].OtherPayerAmountsPaid {
					payers[0].OtherPayerAmountsPaid[i] = requestsegment.OtherPayerAmountPaid{}
				}
				for i := range payers[0].OtherPayerPatientResponsibilityAmounts {
					payers[0].OtherPayerPatientResponsibilityAmounts[i] = requestsegment.OtherPayerPatientResponsibility{}
				}
			},
			wanted: map[string][]string{
				"4C": {"1"},
				"5C": {"02"},
				"HB": {"1"},
				"HC": {"07"},
				"DV": {"200{"},
				"NR": {"1"},
				"NQ": {"60{"},
			},
		},
		{
			name: "everything cleared but the date keeps the payer",
			clear: func(payers []requestsegment.OtherPayer) {
				date := payers[0].Date
				clearPayerOwnFields(&payers[0])
				payers[0].Date = date
				for i := range payers[0].OtherPayerAmountsPaid {
					payers[0].OtherPayerAmountsPaid[i] = requestsegment.OtherPayerAmountPaid{}
				}
				for i := range payers[0].OtherPayerPatientResponsibilityAmounts {
					payers[0].OtherPayerPatientResponsibilityAmounts[i] = requestsegment.OtherPayerPatientResponsibility{}
				}
			},
			wanted: map[string][]string{
				"4C": {"2"},
				"5C": {"02"},
				"E8": {"20231219", "20231219"},
				"HB": {"1"},
				"HC": {"07"},
				"DV": {"200{"},
				"NR": {"1"},
				"NQ": {"60{"},
			},
		},
		{
			name: "everything cleared and a zero date drops the payer and its counters",
			clear: func(payers []requestsegment.OtherPayer) {
				clearPayerOwnFields(&payers[0])
				payers[0].Date = &time.Time{}
				for i := range payers[0].OtherPayerAmountsPaid {
					payers[0].OtherPayerAmountsPaid[i] = requestsegment.OtherPayerAmountPaid{}
				}
				for i := range payers[0].OtherPayerPatientResponsibilityAmounts {
					payers[0].OtherPayerPatientResponsibilityAmounts[i] = requestsegment.OtherPayerPatientResponsibility{}
				}
			},
			wanted: map[string][]string{
				"4C": {"1"},
				"5C": {"02"},
				"E8": {"20231219"},
				"HB": {"1"},
				"HC": {"07"},
				"DV": {"200{"},
				"NR": {"1"},
				"NQ": {"60{"},
			},
		},
		{
			name: "every payer cleared drops the segment",
			clear: func(payers []requestsegment.OtherPayer) {
				for i := range payers {
					payers[i] = requestsegment.OtherPayer{}
				}
			},
			wanted: map[string][]string{
				"AM05": {},
				"4C":   {},
				"5C":   {},
				"HB":   {},
				"NR":   {},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			obj := request.Billing{}
			if err := claimdeserializer.DeserializeType(raw, &obj); err != nil {
				t.Fatal(err)
			}

			cob := obj.Claims[0].CoordinationOfBenefits
			// Verify the data in the sample transaction before asserting the test.
			assertInt(t, "Other payer count", cob.Count, 2)
			payers := cob.OtherPayer
			if len(payers) != 2 {
				t.Fatalf("Other payers count mismatch. Wanted: 2   Got: %v", len(payers))
			}
			for i, want := range []struct {
				coverageType     string
				amountsPaid      int
				responsibilities int
			}{
				{coverageType: "01", amountsPaid: 2, responsibilities: 1},
				{coverageType: "02", amountsPaid: 1, responsibilities: 1},
			} {
				assertString(t, fmt.Sprintf("Other payer[%d] coverage type", i), payers[i].CoverageType, want.coverageType)
				if payers[i].Date == nil || payers[i].Date.Format("20060102") != "20231219" {
					t.Fatalf("Other payer[%d] date mismatch. Wanted: 20231219   Got: %v", i, payers[i].Date)
				}
				assertInt(t, fmt.Sprintf("Other payer[%d] amount paid count", i), payers[i].OtherPayerAmountPaidCount, want.amountsPaid)
				assertInt(t, fmt.Sprintf("Other payer[%d] patient responsibility count", i), payers[i].OtherPayerPatientResponsibilityAmountCount, want.responsibilities)
				if len(payers[i].OtherPayerAmountsPaid) != want.amountsPaid || len(payers[i].OtherPayerPatientResponsibilityAmounts) != want.responsibilities {
					t.Fatalf("Other payer[%d] shape mismatch. Wanted: %v amounts paid, %v responsibilities   Got: %+v", i, want.amountsPaid, want.responsibilities, payers[i])
				}
			}

			tc.clear(payers)

			for _, serialize := range []struct {
				name string
				run  func() (string, error)
			}{
				{"direct", func() (string, error) { return Serialize(&obj) }},
				{"via JSON", func() (string, error) { return jsonRoundTripSerialize(obj) }},
			} {
				serialized, err := serialize.run()
				if err != nil {
					t.Fatalf("%v serialization failed: %v", serialize.name, err)
				}

				for code, want := range tc.wanted {
					assertFieldValues(t, serialized, code, want)
				}
			}
		})
	}
}

func Test_AllClearedDualMappedRepeatingItemsFallBackToD0Scalars(t *testing.T) {
	obj := request.Billing{}
	if err := claimdeserializer.DeserializeType(REQUEST_B1, &obj); err != nil {
		t.Fatal(err)
	}

	// Verify the data in the sample transaction before asserting the test.
	assertString(t, "Patient id qualifier", obj.Patient.IdQualifier, "99")
	assertString(t, "Patient id", obj.Patient.Id, "VERI")
	if len(obj.Patient.Ids) != 1 {
		t.Fatalf("Patient ids count mismatch. Wanted: 1   Got: %v", len(obj.Patient.Ids))
	}

	obj.Patient.Ids[0] = requestsegment.PatientId{}

	serialized, err := Serialize(&obj)
	if err != nil {
		t.Fatal(err)
	}

	assertFieldValues(t, serialized, "CX", []string{"99"})
	assertFieldValues(t, serialized, "CY", []string{"VERI"})
}

// A received count that contradicts the actual occurrences is deliberately
// corrected on rebuild (seen in production: AM21 UF=4 over two additional
// messages, UF=11 over five). The message content itself round-trips in full;
// only the count is normalized to the true occurrence count.
func Test_RoundTripNormalizesMismatchedCounts(t *testing.T) {
	fs := string(ncpdp.FIELD)
	ss := string(ncpdp.SEGMENT)
	gs := string(ncpdp.GROUP)

	raw := "D0B11A011234567893     20231219" +
		gs + ss + fs + "AM21" + fs + "ANP" + fs + "F3AUTH123456" +
		fs + "UF4" +
		fs + "UH01" + fs + "FQMember redetermination reqd as of 2026" +
		fs + "UG+" +
		fs + "UH02" + fs + "FQ11." +
		ss + fs + "AM22" + fs + "EM1" + fs + "D26000001"

	obj := response.Billing{}
	if err := claimdeserializer.DeserializeType(raw, &obj); err != nil {
		t.Fatal(err)
	}

	status := obj.Claims[0].Status
	if len(status.AdditionalMessages) != 2 {
		t.Fatalf("Additional message count mismatch. Wanted: 2   Got: %v", len(status.AdditionalMessages))
	}

	for _, serialize := range []struct {
		name string
		run  func() (string, error)
	}{
		{"direct", func() (string, error) { return Serialize(&obj) }},
		{"via JSON", func() (string, error) { return jsonRoundTripSerialize(obj) }},
	} {
		serialized, err := serialize.run()
		if err != nil {
			t.Fatalf("%v serialization failed: %v", serialize.name, err)
		}

		assertFieldValues(t, serialized, "UF", []string{"2"})
		assertFieldValues(t, serialized, "UH", []string{"01", "02"})
		assertFieldValues(t, serialized, "FQ", []string{"Member redetermination reqd as of 2026", "11."})
	}
}

// An omitted required count is supplied on rebuild (seen in production: B3
// responses carrying UH/FQ additional messages with no UF at all; the D.0
// standard requires 130-UF whenever 526-FQ is used).
func Test_RoundTripAddsOmittedRequiredCount(t *testing.T) {
	fs := string(ncpdp.FIELD)
	ss := string(ncpdp.SEGMENT)
	gs := string(ncpdp.GROUP)

	raw := "D0B31A011234567893     20231219" +
		gs + ss + fs + "AM21" + fs + "ANP" + fs + "F3AUTH123456" +
		fs + "UH01" + fs + "FQPlan limit reached, authorization on file" +
		ss + fs + "AM22" + fs + "EM1" + fs + "D26000001"

	obj := response.Rebill{}
	if err := claimdeserializer.DeserializeType(raw, &obj); err != nil {
		t.Fatal(err)
	}

	status := obj.Claims[0].Status
	if len(status.AdditionalMessages) != 1 {
		t.Fatalf("Additional message count mismatch. Wanted: 1   Got: %v", len(status.AdditionalMessages))
	}
	if status.AdditionalMessageCount != nil {
		t.Errorf("Parsed count mismatch. Wanted: nil (not sent)   Got: %v", *status.AdditionalMessageCount)
	}

	for _, serialize := range []struct {
		name string
		run  func() (string, error)
	}{
		{"direct", func() (string, error) { return Serialize(&obj) }},
		{"via JSON", func() (string, error) { return jsonRoundTripSerialize(obj) }},
	} {
		serialized, err := serialize.run()
		if err != nil {
			t.Fatalf("%v serialization failed: %v", serialize.name, err)
		}

		assertFieldValues(t, serialized, "UF", []string{"1"})
		assertFieldValues(t, serialized, "UH", []string{"01"})
		assertFieldValues(t, serialized, "FQ", []string{"Plan limit reached, authorization on file"})
	}
}

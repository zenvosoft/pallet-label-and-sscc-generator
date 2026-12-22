package logistic

import (
	"strings"
	"testing"
	"time"
)

func sample() Data {
	return Data{From: []string{"Mill Ltd", "River Road 1", "Oldtown"}, To: []string{"Shop AG", "Market 5", "80331 Munich"}, Postal: "80331", GLN: "4012345000009", Order: "PO-4711",
		SSCC: "340123450000000017", Gross: 812.5, Lines: []Line{{GTIN: "04012345000016", Name: "Wheat flour 10 x 1 kg", Lot: "L2612A", Date: time.Date(2027, 12, 31, 0, 0, 0, 0, time.UTC), DateAI: "15", Cases: 72}}}
}

func TestDraw(t *testing.T) {
	for _, f := range Formats {
		for _, dpi := range []int{203, 300, 600} {
			d, err := Draw(f, dpi, sample())
			if err != nil {
				t.Errorf("%s %d: %v", f.Code, dpi, err)
				continue
			}
			if len(d.Warnings) > 0 {
				t.Errorf("%s %d: %v", f.Code, dpi, d.Warnings)
			}
			codes := strings.Join(d.Codes, " ")
			if d.Codes[len(d.Codes)-1] != "(00)340123450000000017" {
				t.Errorf("%s: the SSCC is not the lowest barcode: %v", f.Code, d.Codes)
			}
			for _, part := range []string{"(02)04012345000016", "(37)72", "(15)271231", "(10)L2612A"} {
				if !strings.Contains(codes, part) {
					t.Errorf("%s: %s is missing in %v", f.Code, part, d.Codes)
				}
			}
			city := false
			for _, s := range d.Shapes {
				city = city || s.Text == "80331 Munich"
			}
			if f.Code == "a5" && !city {
				t.Error("a5 does not show the whole address")
			}
			if f.Code == "a5" && !strings.Contains(codes, "(3301)008125") {
				t.Errorf("a5 has no gross weight: %v", d.Codes)
			}
		}
	}
}

func TestMixed(t *testing.T) {
	d := sample()
	for range 30 {
		d.Lines = append(d.Lines, d.Lines[0])
	}
	f, _ := Find("a6")
	got, err := Draw(f, 203, d)
	if err != nil {
		t.Fatal(err)
	}
	codes := strings.Join(got.Codes, " ")
	if strings.Contains(codes, "(02)") || strings.Contains(codes, "(37)") || len(got.Warnings) > 0 {
		t.Errorf("codes %v, warnings %v", got.Codes, got.Warnings)
	}
	more := false
	for _, s := range got.Shapes {
		more = more || strings.Contains(s.Text, "more, see the despatch list")
	}
	if !more {
		t.Error("the end of the list is not marked")
	}
}

func TestTooLong(t *testing.T) {
	d := sample()
	d.Lines[0].Lot = "ABCDEFGHIJKLMNOPQRST"
	a6, _ := Find("a6")
	if _, err := Draw(a6, 203, d); err == nil {
		t.Error("a lot of 20 letters was put on A6")
	}
	a5, _ := Find("a5")
	if _, err := Draw(a5, 203, d); err == nil {
		t.Error("a lot of 20 letters was put on A5")
	}
	d.Lines[0].Lot = d.Lines[0].Lot[:18]
	if got, err := Draw(a5, 203, d); err != nil || len(got.Warnings) > 0 {
		t.Errorf("A5: %v %v", got.Warnings, err)
	}
	d.Lines[0].Lot = "Ä1"
	if _, err := Draw(a5, 203, d); err == nil {
		t.Error("a letter that GS1 does not know was accepted")
	}
	if e := GrossElement(123456.7); e.AI != "3300" || e.Value != "123457" {
		t.Errorf("%+v", e)
	}
}

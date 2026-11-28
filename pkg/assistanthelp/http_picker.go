package assistanthelp

import (
	"encoding/json"
	"fmt"
	"strconv"

	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

// Each owner joins its authorized row as src. Only index entries leave SQL. A
// picker needs neither assessment values nor the full preferences or offer.
const FinancialPickerSQL = `jsonb_build_object(
 'options',CASE WHEN $3::text IN ('','options') THEN (SELECT jsonb_agg(jsonb_build_object('id',x->'candidate_id','name',x->'product_name') ORDER BY n) FROM jsonb_array_elements(NULLIF(src.result->'candidates','null'::jsonb)) WITH ORDINALITY AS options(x,n) WHERE n<=120) END,
 'changes',CASE WHEN $3 IN ('','changes') THEN (SELECT jsonb_agg(x->'path' ORDER BY n) FROM jsonb_array_elements(NULLIF(src.result->'changes','null'::jsonb)) WITH ORDINALITY AS changes(x,n) WHERE n<=10) END,
 'cashflow',($3 IN ('','assessment') AND jsonb_typeof(src.result->'financial')='object'),
 'gap',($3 IN ('','assessment') AND jsonb_path_exists(src.result,'$.candidates[*] ? (@.uncovered_need_kopecks > 0)')),
 'purchase',($3 IN ('','assessment') AND src.has_preferences),
 'factors',CASE WHEN $3 IN ('','assessment') THEN (SELECT jsonb_agg(f->'factor_id' ORDER BY n) FROM jsonb_array_elements(NULLIF(src.result->'risk'->'factors','null'::jsonb)) WITH ORDINALITY AS factors(f,n) WHERE n<=120) END,
 'sources',CASE WHEN $3 IN ('','assessment') THEN LEAST(20,COALESCE(jsonb_array_length(NULLIF(src.result->'checks'->'sources','null'::jsonb)),0)) END,
 'original',($3 IN ('','assessment') AND COALESCE(jsonb_array_length(NULLIF(src.result->'original_failure_codes','null'::jsonb)),0)>0))`

func (v *View) SetFinancialPicker(raw []byte, audience pb.Audience) error {
	var index struct {
		Options                           []struct{ ID, Name string }
		Changes, Factors                  []string
		Sources                           int
		Cashflow, Gap, Purchase, Original bool
	}
	if err := json.Unmarshal(raw, &index); err != nil {
		return err
	}
	add := func(id, label string, kind pb.TargetKind) {
		if id != "" {
			v.PickerTargets = append(v.PickerTargets, &pb.Target{Id: id, Kind: kind, Label: label})
		}
	}
	for i, item := range index.Options {
		add(item.ID, fmt.Sprintf("Вариант %d · %s", i+1, item.Name), pb.TargetKind_TARGET_KIND_OPTION)
	}
	for i, path := range index.Changes {
		label := changeLabels[path]
		if label == "" {
			label = fmt.Sprintf("Изменение %d", i+1)
		}
		add("change:"+strconv.Itoa(i), label, pb.TargetKind_TARGET_KIND_CHANGE)
	}
	factor := pb.TargetKind_TARGET_KIND_FACTOR
	if index.Cashflow {
		add("cashflow", "Денежный поток", factor)
	}
	if index.Gap {
		add("amount_gap", "Почему сумма меньше", factor)
	}
	if index.Purchase {
		add("purchase-need", "Потребность бизнеса", factor)
	}
	if audience == pb.Audience_AUDIENCE_ANALYST {
		for i, id := range index.Factors {
			label := factorLabels[id]
			if label == "" {
				label = fmt.Sprintf("Фактор риска %d", i+1)
			}
			add(id, label, factor)
		}
		for i := 0; i < index.Sources; i++ {
			add("source:"+strconv.Itoa(i), fmt.Sprintf("Проверка источника %d", i+1), factor)
		}
		if index.Original {
			add("original-failures", "Почему исходные условия не проходят", factor)
		}
	}
	return nil
}

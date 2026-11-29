package counteroffer

import (
	"encoding/json"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
)

// HTTPReview translates only the safe schema, retaining exact int64 values and
// free text. This mirrors the bank adapter without importing another service.
func HTTPReview(v *pb.CounterofferReview) (partner.CounterofferReview, error) {
	raw, err := protojson.MarshalOptions{UseProtoNames: true, EmitDefaultValues: true}.Marshal(v)
	if err != nil {
		return partner.CounterofferReview{}, err
	}
	var obj any
	if err = json.Unmarshal(raw, &obj); err != nil {
		return partner.CounterofferReview{}, err
	}
	normalize(obj)
	raw, err = json.Marshal(obj)
	if err != nil {
		return partner.CounterofferReview{}, err
	}
	var out partner.CounterofferReview
	err = json.Unmarshal(raw, &out)
	return out, err
}

func normalize(v any) {
	switch x := v.(type) {
	case map[string]any:
		for key, value := range x {
			if key == "security_kinds" {
				if values, ok := value.([]any); ok {
					for i, value := range values {
						if s, ok := value.(string); ok {
							values[i] = strings.TrimPrefix(s, "SECURITY_KIND_")
						}
					}
				}
			}
			if s, ok := value.(string); ok {
				// Convert enum fields only. Explanations, comments and descriptions must
				// retain their exact content, including enum-like prefixes.
				var prefix string
				switch key {
				case "status":
					prefix = "COUNTEROFFER_STATUS_"
				case "action":
					prefix = "COUNTEROFFER_ACTION_"
				case "result":
					prefix = "COUNTEROFFER_DECISION_RESULT_"
				case "block_reason":
					prefix = "COUNTEROFFER_BLOCK_REASON_"
				case "financing_mode":
					prefix = "FINANCING_MODE_"
				case "kind":
					prefix = "SECURITY_KIND_"
				case "repayment_method":
					prefix = "REPAYMENT_METHOD_"
				case "interest_day_count":
					prefix = "INTEREST_DAY_COUNT_"
				}
				if prefix != "" {
					x[key] = strings.TrimPrefix(s, prefix)
				}
				switch key {
				case "version", "proposal_version", "product_version", "amount_kopecks", "payment_limit_kopecks", "payment_kopecks", "principal_kopecks", "interest_kopecks", "balance_kopecks":
					x[key] = json.Number(s)
				}
			} else {
				normalize(value)
			}
		}
		if x["block_reason"] == "UNSPECIFIED" {
			delete(x, "block_reason")
		}
	case []any:
		for _, value := range x {
			normalize(value)
		}
	}
}

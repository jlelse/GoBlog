package activitypub

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
)

// JSON v2 cannot inline Object directly because it implements UnmarshalJSON.
type objectFields Object

func (a Actor) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		objectFields
		ActorFields
	}{objectFields(a.Object), a.ActorFields})
}

func (c Collection) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		objectFields
		CollectionFields
	}{objectFields(c.Object), c.CollectionFields})
}

func (n NaturalLanguageValues) MarshalJSONTo(enc *jsontext.Encoder) error {
	if len(n) == 0 {
		return enc.WriteToken(jsontext.Null)
	}
	return enc.WriteToken(jsontext.String(n[0].Value))
}

func (i ItemCollection) MarshalJSONTo(enc *jsontext.Encoder) error {
	if len(i) == 0 {
		return enc.WriteToken(jsontext.Null)
	}
	return json.MarshalEncode(enc, []Item(i))
}

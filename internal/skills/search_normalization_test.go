package skills

import "testing"

func TestBengaliCatalogNormalization(t *testing.T) {
	r := NewRegistry()
	for _, name := range []string{"android-compose", "excel", "powerpoint"} {
		if err := r.Register(Skill{Name: name, Description: "sample", Content: "body"}); err != nil {
			t.Fatal(err)
		}
	}
	for q, want := range map[string]string{"এন্ড্রয়েড compose": "android-compose", "এন্ড্রয়েড compose": "android-compose", "এক্সেল?": "excel", "পাওয়ারপয়েন্ট।": "powerpoint", "excel": "excel"} {
		hits := r.Discover(q)
		if len(hits) != 1 || hits[0].Name != want {
			t.Errorf("%q expected %s, got %v", q, want, hits)
		}
	}
}

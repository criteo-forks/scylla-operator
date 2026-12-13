package options

import (
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/cache"
)

func TestOperatorOptionsCacheOptions(t *testing.T) {
	t.Parallel()

	tcs := []struct {
		name           string
		watchNamespace string
		want           map[string]cache.Config
	}{
		{
			name:           "all namespaces when watch namespace is empty",
			watchNamespace: "",
			want:           nil,
		},
		{
			name:           "watch namespace only when set",
			watchNamespace: "scylla",
			want:           map[string]cache.Config{"scylla": {}},
		},
	}

	for i := range tcs {
		tc := tcs[i]
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			o := &OperatorOptions{WatchNamespace: tc.watchNamespace}
			got := o.CacheOptions().DefaultNamespaces
			if len(got) != len(tc.want) {
				t.Fatalf("expected namespaces %v, got %v", tc.want, got)
			}
			for ns := range tc.want {
				if _, ok := got[ns]; !ok {
					t.Fatalf("expected namespaces %v, got %v", tc.want, got)
				}
			}
		})
	}
}

package docparse

import "testing"

func TestWordImagePartResolvesPackageMedia(t *testing.T) {
	for _, test := range []struct{ target, want string }{
		{"media/image.png", "word/media/image.png"},
		{"/word/media/image.png", "word/media/image.png"},
		{"/media/image.png", "media/image.png"},
		{"../media/image.png", "media/image.png"},
		{"/media/image%20name.png", "media/image name.png"},
		{"../../media/image.png", ""},
		{"/../media/image.png", ""},
		{"../../word/media/image.png", ""},
		{"/%2e%2e/media/image.png", ""},
		{"/media/../../media/image.png", ""},
		{"../customXml/item.xml", ""},
		{"/docProps/core.xml", ""},
		{"/media/", ""},
		{"/media/image.png?external=1", ""},
		{"https://example.test/media/image.png", ""},
		{"//another-server/media/image.png", ""},
	} {
		t.Run(test.target, func(t *testing.T) {
			got, err := safeWordImagePart(test.target)
			if got != test.want || (err != nil) != (test.want == "") {
				t.Fatalf("resolved %q, err %v, want %q", got, err, test.want)
			}
		})
	}
}

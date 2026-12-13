package dynglance

import (
	"math"
	"testing"
	"time"
)

// Every post has the same comment count and score, so each post's engagement
// before depreciation is exactly 1.0 and only the time-based depreciation differs.
func TestCalculateEngagementTimeDepreciation(t *testing.T) {
	now := time.Now()

	posts := forumPostList{
		{Title: "fresh", CommentCount: 100, Score: 100, TimePosted: now.Add(-1 * time.Hour)},
		{Title: "recent", CommentCount: 100, Score: 100, TimePosted: now.Add(-8 * time.Hour)},
		{Title: "old", CommentCount: 100, Score: 100, TimePosted: now.Add(-50 * time.Hour)},
	}

	posts.calculateEngagement()

	fresh := posts[0].Engagement
	recent := posts[1].Engagement
	old := posts[2].Engagement

	if math.Abs(fresh-1.0) > 1e-6 {
		t.Errorf("fresh post engagement = %v, want 1.0", fresh)
	}

	if recent < 0.9 {
		t.Errorf("8h-old post engagement = %v, want > 0.9 (gradual depreciation)", recent)
	}

	if math.Abs(old-(1.0-maxDepreciation)) > 1e-6 {
		t.Errorf("50h-old post engagement = %v, want %v (floored at 1-maxDepreciation)", old, 1.0-maxDepreciation)
	}

	if !(fresh >= recent && recent > old) {
		t.Errorf("engagement not decreasing with age: fresh=%v recent=%v old=%v", fresh, recent, old)
	}
}

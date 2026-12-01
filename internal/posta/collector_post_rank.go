package posta

import (
	"context"
	"sort"
	"strings"
	"time"

	"posta/internal/jx"
)

// Rank posts on this host before downloading attachments or buying an editorial
// judgement. Uncaptioned media keep their slots. Every fourth readable slot
// draws from the original retrieval order so a caption is never a veto.
func (u *U) rankCollectorPosts(items []jx.M, topic string) int {
	return u.rankCollectorPostWindow(items, topic, 64)
}

func (u *U) rankCollectorPostWindow(items []jx.M, topic string, limit int) int {
	if limit < 2 || len(items) < 2 || u.publisherEncoder == nil {
		return 0
	}

	var docs []string
	var positions []int
	for i, post := range items {
		caption := strings.TrimSpace(contentMetadataToken.ReplaceAllString(jx.Str(post, "text"), "$1 "))
		if caption == EmptyPostText || len(strings.Fields(caption)) < 3 || ImageboardItem(post) {
			continue
		}
		docs = append(docs, trimRunes(caption, 640))
		positions = append(positions, i)
	}
	if len(docs) < 2 {
		return 0
	}
	// Keep the leading retrieval candidates and give the rest of the shortlist
	// representation even when a popular source dominates its first page.
	if len(docs) > limit {
		sample := collectorRankSample(len(docs), limit)
		for dest, src := range sample {
			docs[dest], positions[dest] = docs[src], positions[src]
		}
		docs, positions = docs[:len(sample)], positions[:len(sample)]
	}
	query := topic
	var formats []string
	if p := preparedTopicByTitle(topic); p != nil {
		query += ". " + p.Description
		formats = p.Formats
	} else if publisherPublicIntent(topic, topic) {
		for _, p := range preparedTopics {
			if contains(p.Queries, topic) {
				query = publisherRetrievalQuery(p.Title, topic)
				break
			}
		}
	}
	ctx, cancel := context.WithTimeout(u.Ctx, 12*time.Second)
	defer cancel()
	q, err := u.publisherEncoder.encode(ctx, "query", append([]string{trimRunes(query, 640)}, formats...))
	if err != nil {
		return 0
	}
	var scores []float64
	for offset := 0; offset < len(docs); offset += 16 {
		vectors, err := u.publisherEncoder.encode(ctx, "document", docs[offset:min(offset+16, len(docs))])
		if err != nil {
			break
		}
		for _, v := range vectors {
			score, ok := sourceEmbeddingCosine(q[0], v)
			if !ok {
				return 0
			}
			if len(q) > 1 {
				best := -1.0
				for _, alt := range q[1:] {
					if sim, valid := sourceEmbeddingCosine(alt, v); valid && sim > best {
						best = sim
					}
				}
				score = (score + best) / 2
			}
			scores = append(scores, score)
		}
	}
	rankCollectorSlots(items, positions[:len(scores)], scores)
	return len(scores)
}

func rankCollectorSlots(items []jx.M, positions []int, scores []float64) {
	ranked := make([]int, len(positions))
	for i := range ranked {
		ranked[i] = i
	}
	sort.SliceStable(ranked, func(i, j int) bool { return scores[ranked[i]] > scores[ranked[j]] })
	original := append([]jx.M(nil), items...)
	used := make([]bool, len(ranked))
	first, best := 0, 0
	for slot, dest := range positions {
		for used[first] {
			first++
		}
		for used[ranked[best]] {
			best++
		}
		pick := ranked[best]
		if slot%4 == 3 {
			pick = first
		}
		items[dest] = original[positions[pick]]
		used[pick] = true
	}
}

func collectorRankSample(total, limit int) []int {
	positions := make([]int, limit)
	head := limit / 2
	for i := range positions {
		positions[i] = i
		if i >= head {
			positions[i] = total - 1 - (limit-1-i)*(total-head-1)/max(1, limit-head-1)
		}
	}
	return positions
}

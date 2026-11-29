// Read-only presentation snapshot. Calendar data is replaced after every
// request; card rendering must not rescan all posts for every group avatar.
export function calendarPresentationIndex(posts, channels, palette) {
    const lanes = new Map();
    const groups = new Map();
    const groupIDs = new Map();
    channels.forEach((channel, i) => {
        if (!lanes.has(channel.id)) lanes.set(channel.id, {
            color: palette[i % palette.length],
            title: channel.title || channel.username || 'Канал',
        });
    });
    for (const post of posts) {
        if (!post.group) continue;
        if (!groups.has(post.group)) {
            groups.set(post.group, []);
            groupIDs.set(post.group, new Set());
        }
        groups.get(post.group).push(post);
        groupIDs.get(post.group).add(post.channel);
    }
    const ids = new Map([...groupIDs].map(([group, values]) => [group, [...values]]));
    const fallback = { color: 'var(--faint)', title: 'Другие' };
    return {
        laneOf: id => lanes.get(id) || fallback,
        groupCopies: post => post.group ? groups.get(post.group) || [] : [post],
        groupChannels: post => post.group ? ids.get(post.group) || [] : [post.channel],
    };
}

// Include all fields that affect the cached DOM. A changed channel title,
// channel order, group membership, full tooltip or media icon must redraw
// even when the publication itself has not changed.
export function calendarCardSignature(post, mode, rows, past, index) {
    const lane = index.laneOf(post.channel);
    const group = index.groupChannels(post).map(id => {
        const { color, title } = index.laneOf(id);
        return [id, color, title];
    });
    return JSON.stringify([
        mode, rows, post.status, post.at, post.text, post.full_text,
        post.thumb_url, post.media, post.kind, post.group, post.forecast,
        Boolean(post.duplicate), post.error, post.channel, past,
        lane.color, lane.title, group,
    ]);
}

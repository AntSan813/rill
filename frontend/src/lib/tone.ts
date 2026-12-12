export const tones = ["marigold", "orchid", "lilac", "rose"] as const;
export const toneFor = (id: string) => tones[Array.from(id).reduce((sum, char) => sum + char.charCodeAt(0), 0) % tones.length];

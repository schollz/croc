import { describe, expect, it } from "vitest";
import blogSEO from "./blog-seo.json";
import {
  blogPosts,
  blogWordCount,
  getBlogPost,
  getHomeBlogPosts,
  readingMinutes,
} from "./blog-posts";

describe("blog posts", () => {
  it("ships fourteen notes and six substantial, addressable release updates", () => {
    expect(blogPosts).toHaveLength(20);
    expect(new Set(blogPosts.map((post) => post.slug)).size).toBe(20);
    expect(blogPosts.map((post) => post.slug)).toEqual([
      "croc-v11-7-release-update",
      "what-it-costs-to-run-croc",
      "croc-defaults-to-p384",
      "why-croc-is-secure",
      "croc-v11-6-release-update",
      "croc-v11-5-release-update",
      "share-terminal-with-croc-ssh",
      "croc-v11-4-release-update",
      "croc-v11-3-release-update",
      "croc-cli-speed-comparison",
      "croc-v11-release-update",
      "compare-file-transfer-tools",
      "share-stored-file-with-group",
      "stored-transfer-one-download",
      "browser-meets-terminal",
      "send-file-from-browser",
      "pake-step-by-step",
      "what-four-word-code-does",
      "how-croc-moves-a-file",
      "why-croc-works-this-way",
    ]);
    expect(blogPosts.filter((post) => post.kind === "note")).toHaveLength(14);
    expect(blogPosts.filter((post) => post.kind === "update")).toHaveLength(6);

    for (const post of blogPosts) {
      expect(post.slug).toMatch(/^[a-z0-9]+(?:-[a-z0-9]+)*$/);
      expect(post.blocks.length).toBeGreaterThan(0);
      expect(post.blocks.filter((block) => block.type === "heading" && block.size !== "small").length).toBeLessThanOrEqual(3);
      expect(post.wordCount).toBe(blogWordCount(post.blocks));
      expect(post.readingMinutes).toBe(readingMinutes(post.blocks));
      expect(post.readingMinutes).toBeGreaterThanOrEqual(1);
      expect(post.keywords.length).toBeGreaterThanOrEqual(4);
      expect(post.relatedSlugs).toHaveLength(2);
      expect(new Set(post.relatedSlugs).size).toBe(2);
      expect(post.relatedSlugs).not.toContain(post.slug);
      for (const relatedSlug of post.relatedSlugs) {
        expect(getBlogPost(relatedSlug)).toBeDefined();
      }
      expect(post.image).toBe(`/blog/images/${post.slug}.webp`);
      expect(post.socialImage).toBe(`/blog/images/${post.slug}.jpg`);
      expect(post.imageAlt.length).toBeGreaterThan(40);
      expect(["note", "update"]).toContain(post.kind);
      expect(getBlogPost(post.slug)).toBe(post);

      for (const block of post.blocks) {
        if ((block.type === "paragraph" || block.type === "aside") && block.links) {
          for (const link of block.links) {
            expect(block.text).toContain(link.label);
            expect(link.href).toMatch(/^(https:\/\/|\/blog\/)/);
          }
        }
      }

      const seo = blogSEO.posts.find((entry) => entry.slug === post.slug);
      const seoTitle = seo && "seoTitle" in seo ? seo.seoTitle : post.title;
      expect(post.seoTitle).toBe(seoTitle);
      expect(seo).toMatchObject({
        title: post.title,
        description: post.description,
        category: post.category,
        publishedAt: post.publishedAt,
        wordCount: post.wordCount,
        readingMinutes: post.readingMinutes,
      });
      expect(seo && "kind" in seo ? seo.kind : "note").toBe(post.kind);
    }
  });

  it("does not resolve an unknown article", () => {
    expect(getBlogPost("not-a-real-field-note")).toBeUndefined();
  });

  it("keeps the security guide on the home page when newer posts arrive", () => {
    const security = getBlogPost("why-croc-is-secure")!;
    const newer = [1, 2, 3].map((number) => ({
      ...security,
      slug: `newer-post-${number}`,
      featuredOnHome: false,
      publishedAt: "2027-01-01",
    }));

    expect(getHomeBlogPosts([...newer, security]).map((post) => post.slug)).toEqual([
      security.slug,
      "newer-post-1",
      "newer-post-2",
    ]);
    expect(getHomeBlogPosts().filter((post) => post.slug === security.slug)).toHaveLength(1);
  });

  it("orders both comparison matrices from most filled circles to least", () => {
    const post = getBlogPost("compare-file-transfer-tools");
    const tables = post?.blocks.filter((block) => block.type === "table") ?? [];
    const [capabilityTable, architectureTable] = tables;
    expect(capabilityTable).toBeDefined();
    expect(architectureTable).toBeDefined();

    const scores = capabilityTable.rowOrder?.map((tool) => {
      const row = capabilityTable.rows.find(
        (candidate) => candidate.cells[0] === tool,
      );
      expect(row).toBeDefined();
      return capabilityTable.indicatorColumns?.reduce((score, columnIndex) => {
        const marker = row?.cells[columnIndex].charAt(0);
        return score + (marker === "●" ? 1 : marker === "◐" ? 0.5 : 0);
      }, 0) ?? 0;
    }) ?? [];

    expect(capabilityTable.rowOrder).toHaveLength(capabilityTable.rows.length);
    expect(scores).toEqual([...scores].sort((left, right) => right - left));
    expect(architectureTable.rowOrder).toEqual(capabilityTable.rowOrder);
  });
});

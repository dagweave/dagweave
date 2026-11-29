// What in a workflow may have worked on a laptop and will not on a cluster. Only
// image names are read: nothing tells Dagweave what a laptop's Docker holds, so
// these are the names that usually mean an image was built there, and :latest,
// which a cluster resolves on its own.

export type LocalOnlyWarning = {
  image: string;
  why: "built-here" | "latest";
};

// Tags people give an image they have just built and not pushed.
const DEV_TAG = /^(dev|devel|develop|local|test|wip|snapshot)([-._].*)?$/i;
// A registry on the laptop itself is one no cluster can reach.
const LOCAL_HOST = /^(localhost|127\.0\.0\.1|host\.docker\.internal)(:\d+)?$|\.local(:\d+)?$/i;

// Every image the compiled workflow names, once each: on a container, and as the
// value of a parameter called image, which is how a catalog step carries one.
export function imagesIn(yaml: string): string[] {
  const seen = new Set<string>();
  const direct = /^\s*(?:-\s+)?image:\s*["']?([^\s"'#]+)/gm;
  const param = /name:\s*["']?[\w-]*image["']?\s*\n\s*value:\s*["']?([^\s"'#]+)/gi;
  for (const m of [...yaml.matchAll(direct), ...yaml.matchAll(param)]) {
    seen.add(m[1]);
  }
  return [...seen];
}

function parts(ref: string): { host: string; tag: string; digest: boolean } {
  const [name, digest] = ref.split("@");
  const slash = name.indexOf("/");
  const first = slash === -1 ? "" : name.slice(0, slash);
  // Docker reads the first segment as a registry only when it looks like a host.
  const host = first.includes(".") || first.includes(":") || first === "localhost" ? first : "";
  const lastSlash = name.lastIndexOf("/");
  const colon = name.lastIndexOf(":");
  const tag = colon > lastSlash ? name.slice(colon + 1) : "";
  return { host, tag, digest: digest !== undefined };
}

export function localOnlyWarnings(images: string[]): LocalOnlyWarning[] {
  const out: LocalOnlyWarning[] = [];
  for (const image of images) {
    // A parameter is only an image name once the run fills it in.
    if (image.includes("{{")) continue;
    const { host, tag, digest } = parts(image);
    if (LOCAL_HOST.test(host) || DEV_TAG.test(tag)) {
      out.push({ image, why: "built-here" });
    } else if (!digest && (tag === "" || tag === "latest")) {
      out.push({ image, why: "latest" });
    }
  }
  return out;
}

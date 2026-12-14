// Stands in for Node's path. Without a file system, the SDK needs only
// isAbsolute, to check the file names of a skill.
const none = () => {
  throw new Error("The runner gives the A2UI SDK no file system.");
};
export const posix = { isAbsolute: (path) => path.startsWith("/") };
export const win32 = { isAbsolute: (path) => /^([A-Za-z]:)?[\\/]/.test(path) };
export const isAbsolute = posix.isAbsolute;
export const basename = none;
export const dirname = none;
export const join = none;
export const relative = none;
export const resolve = none;
export const sep = "/";
export default {
  posix,
  win32,
  isAbsolute,
  basename,
  dirname,
  join,
  relative,
  resolve,
  sep,
};

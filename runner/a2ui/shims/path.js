// What the SDK takes from Node's path without a file system: whether a path
// is absolute, as it checks the names of the files of skills.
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

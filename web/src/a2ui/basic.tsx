import {
  createComponentImplementation,
  type ReactComponentImplementation,
} from "@a2ui/react";
import {
  AudioPlayerApi,
  ButtonApi,
  CardApi,
  CheckBoxApi,
  ChoicePickerApi,
  ColumnApi,
  DateTimeInputApi,
  DividerApi,
  IconApi,
  ImageApi,
  ListApi,
  ModalApi,
  RowApi,
  SliderApi,
  TabsApi,
  TextApi,
  TextFieldApi,
  VideoApi,
} from "@a2ui/web_core/catalogs/basic/v1";
import {
  createContext,
  type CSSProperties,
  useContext,
  useEffect,
  useId,
  useRef,
  useState,
} from "react";
import { cls } from "../lib/cls.ts";
import { Icon as Glyph } from "../ui/Icon.tsx";
import type { IconName } from "../ui/icons.ts";
import { Markdown } from "../screens/workspace/Markdown.tsx";
import { type Children, grow, kids } from "./layout.tsx";
import { useStanding } from "./standing.ts";
import { Errors, Unloaded } from "./views.tsx";

// The implementations of the basic catalog of A2UI, as the console looks.

// Whether a text is the label of a control, which shows it on one line.
const Inline = createContext(false);

const Text = createComponentImplementation(TextApi, ({ props }) => {
  const inline = useContext(Inline);
  const text = String(props.text ?? "");
  if (inline) return <span>{text.replace(/\*\*|__|`/g, "")}</span>;
  if (props.variant === "caption") {
    return (
      <p className="a2-caption" style={grow(props.weight)}>
        {text}
      </p>
    );
  }
  return (
    <div className="a2-text" style={grow(props.weight)}>
      <Markdown text={text} />
    </div>
  );
});

// What a video or a sound may be loaded from: the console's own origin, or
// the data of the message. An agent's address elsewhere would tell another
// site who reads the conversation.
function loadable(url: string): boolean {
  if (/^(data:(image|video|audio)\/|blob:)/i.test(url)) return true;
  try {
    return new URL(url, location.href).origin === location.origin;
  } catch {
    return false;
  }
}

const SIZES: Record<string, string> = {
  icon: "a2-img-icon",
  avatar: "a2-img-avatar",
  smallFeature: "a2-img-sm",
  mediumFeature: "a2-img-md",
  largeFeature: "a2-img-lg",
  header: "a2-img-header",
};

const FITS: Record<string, CSSProperties["objectFit"]> = {
  contain: "contain",
  cover: "cover",
  fill: "fill",
  none: "none",
  scaleDown: "scale-down",
};

// A picture may also be at another site, over HTTPS. The
// Content-Security-Policy of the installation decides whether the browser
// loads it from there, and a picture that does not load shows as missing.
const Image = createComponentImplementation(ImageApi, ({ props }) => {
  const url = String(props.url ?? "");
  const size = SIZES[props.variant ?? "mediumFeature"];
  const [failed, setFailed] = useState<string>();
  if (failed === url || !(loadable(url) || /^https:/i.test(url)))
    return <Unloaded text={props.description ?? undefined} size={size} />;
  return (
    <img
      className={cls("a2-img", size)}
      src={url}
      alt={props.description ?? ""}
      onError={() => setFailed(url)}
      style={{ objectFit: FITS[props.fit ?? "fill"], ...grow(props.weight) }}
    />
  );
});

// The icons of A2UI, as the icons of the console.
const ICONS: Record<string, IconName> = {
  accountCircle: "user",
  add: "plus",
  arrowBack: "arrow",
  arrowForward: "arrow",
  attachFile: "clip",
  calendarToday: "clock",
  check: "check",
  close: "x",
  delete: "trash",
  download: "download",
  edit: "edit",
  event: "clock",
  error: "fail",
  favorite: "spark",
  folder: "folder",
  help: "info",
  home: "grid",
  info: "info",
  locationOn: "globe",
  lock: "lock",
  lockOpen: "lock",
  mail: "chat",
  menu: "list",
  moreHoriz: "dots",
  moreVert: "dots",
  notifications: "info",
  payment: "key",
  person: "user",
  photo: "image",
  print: "doc",
  refresh: "refresh",
  search: "search",
  send: "arrow",
  settings: "set",
  share: "out",
  shoppingCart: "box",
  star: "spark",
  stop: "stop",
  upload: "upload",
  visibility: "eye",
  warning: "warn",
};

const Icon = createComponentImplementation(IconApi, ({ props }) => {
  const name = props.name as unknown;
  if (name && typeof name === "object" && "svgPath" in name) {
    return (
      <svg className="i a2-icon" viewBox="0 0 24 24" aria-hidden="true">
        <path d={String((name as { svgPath: unknown }).svgPath)} />
      </svg>
    );
  }
  const glyph = ICONS[String(name)];
  if (!glyph) return null;
  return (
    <span
      className={cls("a2-icon", name === "arrowBack" && "back")}
      style={grow(props.weight)}
    >
      <Glyph name={glyph} />
    </span>
  );
});

const Video = createComponentImplementation(VideoApi, ({ props }) => {
  const url = String(props.url ?? "");
  if (!loadable(url)) return <Unloaded size="a2-img-md" />;
  const poster = props.posterUrl ? String(props.posterUrl) : undefined;
  return (
    <video
      className="a2-video"
      src={url}
      poster={poster && loadable(poster) ? poster : undefined}
      controls
      style={grow(props.weight)}
    />
  );
});

const AudioPlayer = createComponentImplementation(
  AudioPlayerApi,
  ({ props }) => {
    const url = String(props.url ?? "");
    return (
      <div className="a2-audio" style={grow(props.weight)}>
        {props.description && <span>{props.description}</span>}
        {loadable(url) ? (
          <audio src={url} controls />
        ) : (
          <Unloaded text={props.description ?? undefined} />
        )}
      </div>
    );
  },
);

const JUSTIFY: Record<string, string> = {
  start: "flex-start",
  center: "center",
  end: "flex-end",
  spaceBetween: "space-between",
  spaceAround: "space-around",
  spaceEvenly: "space-evenly",
  stretch: "stretch",
};
const ALIGN: Record<string, string> = {
  start: "flex-start",
  center: "center",
  end: "flex-end",
  stretch: "stretch",
};

const Row = createComponentImplementation(RowApi, ({ props, buildChild }) => (
  <div
    className="a2-row"
    style={{
      justifyContent: JUSTIFY[props.justify ?? "start"],
      alignItems: ALIGN[props.align ?? "stretch"],
      ...grow(props.weight),
    }}
  >
    {kids(props.children as Children, buildChild)}
  </div>
));

const Column = createComponentImplementation(
  ColumnApi,
  ({ props, buildChild }) => (
    <div
      className="a2-col"
      style={{
        justifyContent: JUSTIFY[props.justify ?? "start"],
        alignItems: ALIGN[props.align ?? "stretch"],
        ...grow(props.weight),
      }}
    >
      {kids(props.children as Children, buildChild)}
    </div>
  ),
);

const List = createComponentImplementation(ListApi, ({ props, buildChild }) => (
  <div
    className={cls("a2-list", props.direction === "horizontal" && "across")}
    role="list"
    style={{
      alignItems: ALIGN[props.align ?? "stretch"],
      ...grow(props.weight),
    }}
  >
    {kids(props.children as Children, buildChild).map((child, index) => (
      <div key={index} role="listitem" className="a2-li">
        {child}
      </div>
    ))}
  </div>
));

const Card = createComponentImplementation(CardApi, ({ props, buildChild }) => (
  <div className="a2-card" style={grow(props.weight)}>
    {buildChild(props.child as string)}
  </div>
));

const Tabs = createComponentImplementation(TabsApi, ({ props, buildChild }) => {
  const [at, setAt] = useState(0);
  const tabs = props.tabs ?? [];
  const shown = Math.min(at, tabs.length - 1);
  const id = useId();
  return (
    <div className="a2-tabs" style={grow(props.weight)}>
      <div className="a2-tabbar" role="tablist">
        {tabs.map((tab, index) => (
          <button
            key={index}
            type="button"
            role="tab"
            id={`${id}-${index}`}
            aria-selected={index === shown}
            onClick={() => setAt(index)}
          >
            {String(tab.title ?? "")}
          </button>
        ))}
      </div>
      {tabs[shown] && (
        <div
          className="a2-tab"
          role="tabpanel"
          aria-labelledby={`${id}-${shown}`}
        >
          {buildChild(tabs[shown].child as string)}
        </div>
      )}
    </div>
  );
});

const Modal = createComponentImplementation(
  ModalApi,
  ({ props, buildChild }) => {
    const dialog = useRef<HTMLDialogElement>(null);
    return (
      <>
        <span
          className="a2-trigger"
          onClickCapture={() => dialog.current?.showModal()}
        >
          {buildChild(props.trigger as string)}
        </span>
        <dialog
          ref={dialog}
          className="dlg a2-modal"
          onPointerDown={(event) => {
            if (event.target === event.currentTarget) dialog.current?.close();
          }}
        >
          <button
            type="button"
            className="ib sm a2-close"
            aria-label="Close"
            onClick={() => dialog.current?.close()}
          >
            <Glyph name="x" />
          </button>
          <div className="a2-modal-b">
            {buildChild(props.content as string)}
          </div>
        </dialog>
      </>
    );
  },
);

const Divider = createComponentImplementation(DividerApi, ({ props }) => (
  <hr className={cls("a2-hr", props.axis === "vertical" && "v")} />
));

const VARIANTS: Record<string, string> = {
  default: "sec",
  primary: "pri",
  borderless: "quiet",
};

const Button = createComponentImplementation(
  ButtonApi,
  ({ props, buildChild, context }) => {
    const { busy, locked } = useStanding();
    const mine = busy === context.componentModel.id;
    return (
      <button
        type="button"
        className={cls("btn", VARIANTS[props.variant ?? "default"])}
        style={grow(props.weight)}
        disabled={locked || !!busy || props.isValid === false}
        aria-busy={mine || undefined}
        onClick={() => void props.action?.()}
      >
        {mine && <span className="ring" />}
        <Inline.Provider value>
          {buildChild(props.child as string)}
        </Inline.Provider>
      </button>
    );
  },
);

const TextField = createComponentImplementation(TextFieldApi, ({ props }) => {
  const { locked } = useStanding();
  const [touched, setTouched] = useState(false);
  const id = useId();
  const variant = props.variant ?? "shortText";
  const value = String(props.value ?? "");
  const common = {
    id,
    className: cls("inp", props.isValid === false && touched && "bad"),
    value,
    placeholder: props.placeholder ?? undefined,
    disabled: locked,
    "aria-invalid": (props.isValid === false && touched) || undefined,
    onBlur: () => setTouched(true),
  };
  return (
    <label className="fld a2-fld" htmlFor={id} style={grow(props.weight)}>
      <span className="lab">{props.label}</span>
      {variant === "longText" ? (
        <textarea
          {...common}
          rows={3}
          onChange={(event) => props.setValue?.(event.target.value)}
        />
      ) : (
        <input
          {...common}
          type={
            variant === "number"
              ? "number"
              : variant === "obscured"
                ? "password"
                : "text"
          }
          onChange={(event) => props.setValue?.(event.target.value)}
        />
      )}
      <Errors shown={touched} errors={props.validationErrors} />
    </label>
  );
});

const CheckBox = createComponentImplementation(CheckBoxApi, ({ props }) => {
  const { locked } = useStanding();
  return (
    <label className="cb a2-cb" style={grow(props.weight)}>
      <input
        type="checkbox"
        checked={!!props.value}
        disabled={locked}
        onChange={(event) => props.setValue?.(event.target.checked)}
      />
      <i />
      <span>{props.label}</span>
    </label>
  );
});

const ChoicePicker = createComponentImplementation(
  ChoicePickerApi,
  ({ props }) => {
    const { locked } = useStanding();
    const [filter, setFilter] = useState("");
    const name = useId();
    const single = props.variant !== "multipleSelection";
    const chosen = new Set((props.value as string[] | undefined) ?? []);
    const options = (props.options ?? []).filter((option) =>
      String(option.label ?? "")
        .toLowerCase()
        .includes(filter.trim().toLowerCase()),
    );
    const pick = (value: string) => {
      if (locked) return;
      if (single) return props.setValue?.([value]);
      const next = new Set(chosen);
      if (next.has(value)) next.delete(value);
      else next.add(value);
      props.setValue?.(
        (props.options ?? [])
          .map((option) => option.value)
          .filter((one) => next.has(one)),
      );
    };
    const chips = props.displayStyle === "chips";
    return (
      <fieldset
        className="a2-pick"
        style={grow(props.weight)}
        disabled={locked}
      >
        {props.label && <legend className="lab">{props.label}</legend>}
        {props.filterable && (
          <span className="inp-i a2-filter">
            <Glyph name="search" />
            <input
              className="inp"
              value={filter}
              placeholder="Filter"
              onChange={(event) => setFilter(event.target.value)}
            />
          </span>
        )}
        <div className={chips ? "a2-chips" : "a2-checks"}>
          {options.map((option) => {
            const on = chosen.has(option.value);
            return chips ? (
              <button
                key={option.value}
                type="button"
                className={cls("a2-chip", on && "on")}
                aria-pressed={on}
                onClick={() => pick(option.value)}
              >
                {on && <Glyph name="check" />}
                {option.label}
              </button>
            ) : (
              <label
                key={option.value}
                className={cls(single ? "a2-radio" : "cb")}
              >
                <input
                  type={single ? "radio" : "checkbox"}
                  name={name}
                  checked={on}
                  onChange={() => pick(option.value)}
                />
                <i />
                <span>{option.label}</span>
              </label>
            );
          })}
        </div>
      </fieldset>
    );
  },
);

const Slider = createComponentImplementation(SliderApi, ({ props }) => {
  const { locked } = useStanding();
  const min = props.min ?? 0;
  const max = props.max ?? 100;
  const value = Number(props.value ?? min);
  const step = props.steps ? (max - min) / props.steps : "any";
  const share = max > min ? ((value - min) / (max - min)) * 100 : 0;
  return (
    <label className="fld a2-slider" style={grow(props.weight)}>
      <span className="lab">
        {props.label}
        <output>{Number.isInteger(value) ? value : value.toFixed(1)}</output>
      </span>
      <input
        type="range"
        min={min}
        max={max}
        step={step}
        value={value}
        disabled={locked}
        style={{ "--at": `${share}%` } as CSSProperties}
        onChange={(event) => props.setValue?.(Number(event.target.value))}
      />
      <span className="a2-ends">
        <span>{min}</span>
        <span>{max}</span>
      </span>
    </label>
  );
});

const DateTimeInput = createComponentImplementation(
  DateTimeInputApi,
  ({ props }) => {
    const { locked } = useStanding();
    const date = props.enableDate !== false;
    const time = !!props.enableTime;
    const type = date && time ? "datetime-local" : time ? "time" : "date";
    const raw = String(props.value ?? "");
    // An input of a date and a time takes neither seconds nor a zone.
    const value =
      type === "datetime-local"
        ? raw.slice(0, 16)
        : type === "date"
          ? raw.slice(0, 10)
          : raw.slice(0, 5);
    const ref = useRef<HTMLInputElement>(null);
    useEffect(() => {
      if (ref.current && props.min) ref.current.min = String(props.min);
      if (ref.current && props.max) ref.current.max = String(props.max);
    }, [props.min, props.max]);
    return (
      <label className="fld a2-fld" style={grow(props.weight)}>
        {props.label && <span className="lab">{props.label}</span>}
        <input
          ref={ref}
          className="inp"
          type={type}
          value={value}
          disabled={locked}
          onChange={(event) => props.setValue?.(event.target.value)}
        />
      </label>
    );
  },
);

export const BASIC: ReactComponentImplementation[] = [
  Text,
  Image,
  Icon,
  Video,
  AudioPlayer,
  Row,
  Column,
  List,
  Card,
  Tabs,
  Modal,
  Divider,
  Button,
  TextField,
  CheckBox,
  ChoicePicker,
  Slider,
  DateTimeInput,
];

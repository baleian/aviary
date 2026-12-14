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
import { Check, Search, X } from "lucide-react";
import {
  createContext,
  type CSSProperties,
  useContext,
  useEffect,
  useId,
  useRef,
  useState,
} from "react";
import { Button as Pressed } from "../ui/Button.tsx";
import { Icon as Glyph } from "../ui/Icon.tsx";
import { iconOf } from "./icons.ts";
import { Missing, Wrong } from "./parts.tsx";
import { Prose } from "../ui/Prose.tsx";
import { type Children, grow, kids, useStanding } from "./standing.tsx";
import styles from "./surface.module.css";

// The components of A2UI's basic catalog, in the app's style.

// Whether a text is the label of a control, which shows it on one line.
const Inline = createContext(false);

const Text = createComponentImplementation(TextApi, ({ props }) => {
  const inline = useContext(Inline);
  const text = String(props.text ?? "");
  if (inline) return <span>{text.replace(/\*\*|__|`/g, "")}</span>;
  if (props.variant === "caption") {
    return (
      <p className={styles.caption} style={grow(props.weight)}>
        {text}
      </p>
    );
  }
  return (
    <div className={styles.text} style={grow(props.weight)}>
      <Prose text={text} />
    </div>
  );
});

// Whether a video or a sound may be loaded from the address: the app's own
// origin, or the message's data. Loading one from another site would tell
// that site who reads the conversation.
function loadable(url: string): boolean {
  if (/^(data:(image|video|audio)\/|blob:)/i.test(url)) return true;
  try {
    return new URL(url, location.href).origin === location.origin;
  } catch {
    return false;
  }
}

const FITS: Record<string, CSSProperties["objectFit"]> = {
  contain: "contain",
  cover: "cover",
  fill: "fill",
  none: "none",
  scaleDown: "scale-down",
};

// A picture may also come from another site over HTTPS: the installation's
// Content-Security-Policy decides whether the browser loads it, and one that
// does not load shows as missing.
const Image = createComponentImplementation(ImageApi, ({ props }) => {
  const url = String(props.url ?? "");
  const variant = props.variant ?? "mediumFeature";
  const [failed, setFailed] = useState<string>();
  if (failed === url || !(loadable(url) || /^https:/i.test(url))) {
    return <Missing what={props.description ?? undefined} variant={variant} />;
  }
  return (
    <img
      className={styles.image}
      data-variant={variant}
      src={url}
      alt={props.description ?? ""}
      onError={() => setFailed(url)}
      style={{ objectFit: FITS[props.fit ?? "cover"], ...grow(props.weight) }}
    />
  );
});

const Icon = createComponentImplementation(IconApi, ({ props }) => {
  const name = props.name as unknown;
  if (name && typeof name === "object" && "svgPath" in name) {
    return (
      <svg
        className={styles.icon}
        viewBox="0 0 24 24"
        aria-hidden
        style={grow(props.weight)}
      >
        <path d={String((name as { svgPath: unknown }).svgPath)} />
      </svg>
    );
  }
  const glyph = iconOf(String(name));
  if (!glyph) return null;
  return (
    <span className={styles.icon} style={grow(props.weight)}>
      <Glyph glyph={glyph} />
    </span>
  );
});

const Video = createComponentImplementation(VideoApi, ({ props }) => {
  const url = String(props.url ?? "");
  if (!loadable(url)) return <Missing variant="mediumFeature" />;
  const poster = props.posterUrl ? String(props.posterUrl) : undefined;
  return (
    <video
      className={styles.video}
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
      <div className={styles.audio} style={grow(props.weight)}>
        {props.description && <span>{props.description}</span>}
        {loadable(url) ? (
          <audio src={url} controls />
        ) : (
          <Missing what={props.description ?? undefined} />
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
    className={styles.row}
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
      className={styles.column}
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
    className={styles.list}
    data-across={props.direction === "horizontal" || undefined}
    role="list"
    style={{
      alignItems: ALIGN[props.align ?? "stretch"],
      ...grow(props.weight),
    }}
  >
    {kids(props.children as Children, buildChild).map((child, index) => (
      <div key={index} role="listitem" className={styles.item}>
        {child}
      </div>
    ))}
  </div>
));

// A card of the agent's, inside the card of its surface: a group set off by
// a hairline, not a card on a card.
const Card = createComponentImplementation(CardApi, ({ props, buildChild }) => (
  <div className={styles.group} style={grow(props.weight)}>
    {buildChild(props.child as string)}
  </div>
));

const Tabs = createComponentImplementation(TabsApi, ({ props, buildChild }) => {
  const [at, setAt] = useState(0);
  const tabs = props.tabs ?? [];
  const shown = Math.min(at, tabs.length - 1);
  const id = useId();
  return (
    <div className={styles.tabs} style={grow(props.weight)}>
      <div className={styles.tabbar} role="tablist">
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
        <div role="tabpanel" aria-labelledby={`${id}-${shown}`}>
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
          className={styles.trigger}
          onClickCapture={() => dialog.current?.showModal()}
        >
          {buildChild(props.trigger as string)}
        </span>
        <dialog
          ref={dialog}
          className={styles.modal}
          onPointerDown={(event) => {
            if (event.target === event.currentTarget) dialog.current?.close();
          }}
        >
          <button
            type="button"
            className={styles.close}
            aria-label="Close"
            onClick={() => dialog.current?.close()}
          >
            <Glyph glyph={X} />
          </button>
          {buildChild(props.content as string)}
        </dialog>
      </>
    );
  },
);

const Divider = createComponentImplementation(DividerApi, ({ props }) => (
  <hr
    className={styles.divider}
    data-vertical={props.axis === "vertical" || undefined}
  />
));

const TONES = {
  default: undefined,
  primary: "primary",
  borderless: "quiet",
} as const;

const Button = createComponentImplementation(
  ButtonApi,
  ({ props, buildChild, context }) => {
    const { busy, locked } = useStanding();
    const mine = busy === context.componentModel.id;
    return (
      <span className={styles.button} style={grow(props.weight)}>
        <Pressed
          tone={TONES[props.variant ?? "default"]}
          disabled={locked || !!busy || props.isValid === false}
          aria-busy={mine || undefined}
          onClick={() => void props.action?.()}
        >
          {mine && <i className={styles.turning} aria-hidden />}
          <Inline.Provider value>
            {buildChild(props.child as string)}
          </Inline.Provider>
        </Pressed>
      </span>
    );
  },
);

const TextField = createComponentImplementation(TextFieldApi, ({ props }) => {
  const { locked } = useStanding();
  const [touched, setTouched] = useState(false);
  const id = useId();
  const variant = props.variant ?? "shortText";
  const wrong = props.isValid === false && touched;
  const common = {
    id,
    className: styles.input,
    value: String(props.value ?? ""),
    placeholder: props.placeholder ?? undefined,
    disabled: locked,
    "aria-invalid": wrong || undefined,
    onBlur: () => setTouched(true),
  };
  return (
    <div className={styles.field} style={grow(props.weight)}>
      {props.label && (
        <label className={styles.label} htmlFor={id}>
          {props.label}
        </label>
      )}
      {variant === "longText" ? (
        <textarea
          {...common}
          rows={4}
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
      <Wrong shown={touched} errors={props.validationErrors} />
    </div>
  );
});

const CheckBox = createComponentImplementation(CheckBoxApi, ({ props }) => {
  const { locked } = useStanding();
  return (
    <label className={styles.check} style={grow(props.weight)}>
      <input
        type="checkbox"
        checked={!!props.value}
        disabled={locked}
        onChange={(event) => props.setValue?.(event.target.checked)}
      />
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
        className={styles.pick}
        style={grow(props.weight)}
        disabled={locked}
      >
        {props.label && <legend className={styles.label}>{props.label}</legend>}
        {props.filterable && (
          <span className={styles.filter}>
            <Glyph glyph={Search} />
            <input
              className={styles.input}
              value={filter}
              placeholder="Filter"
              aria-label="Filter"
              onChange={(event) => setFilter(event.target.value)}
            />
          </span>
        )}
        <div className={chips ? styles.chips : styles.choices}>
          {options.map((option) => {
            const on = chosen.has(option.value);
            return chips ? (
              <button
                key={option.value}
                type="button"
                className={styles.chip}
                aria-pressed={on}
                onClick={() => pick(option.value)}
              >
                {on && <Glyph glyph={Check} size={14} />}
                {option.label}
              </button>
            ) : (
              <label key={option.value} className={styles.check}>
                <input
                  type={single ? "radio" : "checkbox"}
                  name={name}
                  checked={on}
                  onChange={() => pick(option.value)}
                />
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
  const id = useId();
  const min = props.min ?? 0;
  const max = props.max ?? 100;
  const value = Number(props.value ?? min);
  const step = props.steps ? (max - min) / props.steps : "any";
  const share = max > min ? ((value - min) / (max - min)) * 100 : 0;
  return (
    <div className={styles.field} style={grow(props.weight)}>
      <span className={styles.label}>
        <label htmlFor={id}>{props.label}</label>
        <output htmlFor={id}>
          {Number.isInteger(value) ? value : value.toFixed(1)}
        </output>
      </span>
      <input
        id={id}
        className={styles.slider}
        type="range"
        min={min}
        max={max}
        step={step}
        value={value}
        disabled={locked}
        style={{ "--at": `${share}%` } as CSSProperties}
        onChange={(event) => props.setValue?.(Number(event.target.value))}
      />
    </div>
  );
});

const DateTimeInput = createComponentImplementation(
  DateTimeInputApi,
  ({ props }) => {
    const { locked } = useStanding();
    const id = useId();
    const date = props.enableDate !== false;
    const time = !!props.enableTime;
    const type = date && time ? "datetime-local" : time ? "time" : "date";
    const raw = String(props.value ?? "");
    // The inputs take no time zone, so the value keeps only its date, its
    // time to the minute, or both.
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
      <div className={styles.field} style={grow(props.weight)}>
        {props.label && (
          <label className={styles.label} htmlFor={id}>
            {props.label}
          </label>
        )}
        <input
          ref={ref}
          id={id}
          className={styles.input}
          type={type}
          value={value}
          disabled={locked}
          onChange={(event) => props.setValue?.(event.target.value)}
        />
      </div>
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

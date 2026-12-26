//! Slow the producer at the pipe, before ACP can queue notifications: to a
//! pace, and while the Supervisor has too much to save. The control channel
//! and writes to the harness stay independent.

use std::io;
use std::pin::Pin;
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};
use std::task::{Context, Poll, ready};
use std::time::Duration;

use futures::AsyncRead;
use tokio::time::{Instant, Sleep, sleep_until};

const BYTES_PER_SECOND: usize = 8 << 20;
const LINES_PER_SECOND: usize = 8192;
/// The most that the harness tells at once. The runner takes all of a line to
/// memory, more than once over.
pub(super) const MAX_LINE: usize = 64 << 20;

pub(super) struct Output<R, F> {
    reader: R,
    /// Is ready while there is room for more.
    room: F,
    line: usize,
    /// Whether a line was too long, which ends the connection.
    overlong: Arc<AtomicBool>,
    next: Instant,
    timer: Pin<Box<Sleep>>,
}

impl<R, F: Fn(&Context<'_>) -> Poll<()>> Output<R, F> {
    pub(super) fn new(reader: R, room: F, overlong: Arc<AtomicBool>) -> Self {
        let next = Instant::now();
        Self {
            reader,
            room,
            line: 0,
            overlong,
            next,
            timer: Box::pin(sleep_until(next)),
        }
    }
}

impl<R: AsyncRead + Unpin, F: Fn(&Context<'_>) -> Poll<()> + Unpin> AsyncRead for Output<R, F> {
    fn poll_read(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
        buf: &mut [u8],
    ) -> Poll<io::Result<usize>> {
        // Allow one second of burst plus the current read.
        let due = self.next - Duration::from_secs(1);
        if due > Instant::now() {
            self.timer.as_mut().reset(due);
            ready!(self.timer.as_mut().poll(cx));
        }
        ready!((self.room)(cx));
        let n = ready!(Pin::new(&mut self.reader).poll_read(cx, buf))?;
        let mut lines = 0;
        for chunk in buf[..n].split_inclusive(|b| *b == b'\n') {
            self.line += chunk.len();
            if self.line > MAX_LINE {
                self.overlong.store(true, Ordering::Relaxed);
                return Poll::Ready(Err(io::Error::new(
                    io::ErrorKind::InvalidData,
                    "ACP line too long",
                )));
            }
            if chunk.ends_with(b"\n") {
                self.line = 0;
                lines += 1;
            }
        }
        let seconds =
            (n as f64 / BYTES_PER_SECOND as f64).max(lines as f64 / LINES_PER_SECOND as f64);
        self.next = self.next.max(Instant::now()) + Duration::from_secs_f64(seconds);
        Poll::Ready(Ok(n))
    }
}

#[cfg(test)]
fn roomy(_: &Context<'_>) -> Poll<()> {
    Poll::Ready(())
}

#[tokio::test(start_paused = true)]
async fn pace_before_reading_more_acp() {
    use futures::AsyncReadExt;
    for (chunk, n) in [
        (vec![b'x'; 8192], BYTES_PER_SECOND / 8192),
        (vec![b'\n'; 512], LINES_PER_SECOND / 512),
    ] {
        let input = futures::io::Cursor::new(chunk.repeat(n + 2));
        let mut input = Output::new(input, roomy, Arc::default());
        let mut buf = vec![0; chunk.len()];
        for _ in 0..=n {
            input.read_exact(&mut buf).await.unwrap();
        }
        let before = input.reader.position();
        assert!(futures::poll!(input.read(&mut buf)).is_pending());
        assert_eq!(input.reader.position(), before);
        tokio::time::advance(Duration::from_secs(1)).await;
        input.read_exact(&mut buf).await.unwrap();
        assert_eq!(buf, chunk);
    }
}

#[tokio::test(start_paused = true)]
async fn line_limit_includes_the_newline_across_reads() {
    use futures::io::{AsyncReadExt, Cursor, copy, sink};

    for &last in b"x\n" {
        let mut data = vec![b'x'; 2 * MAX_LINE];
        data.push(last);
        data[MAX_LINE - 1] = b'\n';
        let overlong = Arc::<AtomicBool>::default();
        let mut input = Output::new(Cursor::new(data), roomy, overlong.clone());
        // Read the end of one full line and the beginning of the next together.
        let n = MAX_LINE as u64 - 1;
        assert_eq!(copy((&mut input).take(n), &mut sink()).await.unwrap(), n);
        let mut pair = [0; 2];
        input.read_exact(&mut pair).await.unwrap();
        assert_eq!(&pair, b"\nx");
        assert_eq!(copy((&mut input).take(n), &mut sink()).await.unwrap(), n);
        assert!(!overlong.load(Ordering::Relaxed));
        assert_eq!(
            input.read(&mut pair).await.unwrap_err().kind(),
            io::ErrorKind::InvalidData
        );
        assert!(overlong.load(Ordering::Relaxed));
    }
}

#[tokio::test]
async fn read_nothing_more_without_room() {
    use futures::AsyncReadExt;
    use std::cell::Cell;

    let room = Cell::new(false);
    let ready = |_: &Context<'_>| match room.get() {
        true => Poll::Ready(()),
        false => Poll::Pending,
    };
    let mut input = Output::new(futures::io::Cursor::new([b'x'; 4]), ready, Arc::default());
    let mut buf = [0; 2];
    assert!(futures::poll!(input.read(&mut buf)).is_pending());
    assert_eq!(input.reader.position(), 0);
    room.set(true);
    assert_eq!(input.read(&mut buf).await.unwrap(), 2);
}

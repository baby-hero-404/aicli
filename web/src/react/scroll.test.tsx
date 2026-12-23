// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { MessageList } from "./MessageList.js";

afterEach(cleanup);

// What is shown below the messages can appear late and make the list shorter.
describe("MessageList when its height shrinks", () => {
  function mount() {
    const size = { client: 200 };
    const view = render(<MessageList turns={[]} />);
    const log = screen.getByRole("log");
    Object.defineProperties(log, { scrollHeight: { get: () => 600 }, clientHeight: { get: () => size.client } });
    view.rerender(<MessageList turns={[]} />);
    return { log, size, rerender: () => view.rerender(<MessageList turns={[]} />) };
  }

  it("returns to the end on the next render", () => {
    const { log, size, rerender } = mount();
    expect(log.scrollTop).toBe(400);
    size.client = 150;
    rerender();
    expect(log.scrollTop).toBe(450);
  });

  it("keeps following when a late scroll event finds the list short of the end", () => {
    const { log, size, rerender } = mount();
    size.client = 150;
    fireEvent.scroll(log); // from the scroll before the list shrank: the reader did not move
    rerender();
    expect(log.scrollTop).toBe(450);
  });

  it("stays where the reader scrolled up to", () => {
    const { log, rerender } = mount();
    log.scrollTop = 50;
    fireEvent.scroll(log);
    rerender();
    expect(log.scrollTop).toBe(50);
  });
});

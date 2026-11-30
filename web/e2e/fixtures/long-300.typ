// A 300-page file for the in-place editor's speed test (web/e2e/pdf-textedit.spec.ts).
#set page(paper: "a4", margin: 2cm)
#set text(font: "Libertinus Serif", size: 10pt, lang: "en")
#set par(justify: true)
#for i in range(1, 301) [
  == Section #i

Scheduling shared laboratory instruments by hand leaves many of them idle for long stretches while queues form elsewhere, and the cost of that idleness is rarely measured across a whole department.

  We compared three months of bookings before and after a simple change: requests were collected for a day and then placed by ordering by 20\% of the expected run time against the free slots, shortest first, with a fixed reserve for urgent work. Every instrument, booking and cancellation was recorded automatically.

  Idle time fell from 31\% to 18\% of opening hours, the median wait for a booking dropped from 2.4 to 1.1 days, and urgent requests were never refused. The gain was largest for the two mass spectrometers, whose runs vary most in length.

  A plain rule applied once a day recovers a large share of lost instrument time without new software or staff, and it is easy to explain to everyone who books.

  A plain rule applied once a day recovers a large share of lost instrument time without new software or staff, and it is easy to explain to everyone who books.

  Idle time fell from 31\% to 18\% of opening hours, the median wait for a booking dropped from 2.4 to 1.1 days, and urgent requests were never refused. The gain was largest for the two mass spectrometers, whose runs vary most in length.

  We compared three months of bookings before and after a simple change: requests were collected for a day and then placed by ordering by 20\% of the expected run time against the free slots, shortest first, with a fixed reserve for urgent work. Every instrument, booking and cancellation was recorded automatically.

  Scheduling shared laboratory instruments by hand leaves many of them idle for long stretches while queues form elsewhere, and the cost of that idleness is rarely measured across a whole department.
  #if i < 300 { pagebreak() }
]
